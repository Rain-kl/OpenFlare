// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package automation serves the OpenFlare CLI API, MCP tools, and OAuth flow.
package automation

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cpidentity "github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/ory/fosite"
	"gorm.io/gorm"
)

const (
	schemeHTTP        = "http"
	authorizationPath = automationcontract.OAuthPath + "/authorize"
	tokenPath         = automationcontract.OAuthPath + "/token"
	registerPath      = automationcontract.OAuthPath + "/register"
	revokePath        = automationcontract.OAuthPath + "/revoke"
	metadataPath      = "/.well-known/oauth-protected-resource"
	issuerPath        = "/.well-known/oauth-authorization-server"
	cliClientID       = "openflare-cli"
	grantCode         = "authorization_code"
	grantRefresh      = "refresh_token"
	codeLifetime      = 5 * time.Minute
	accessLifetime    = 15 * time.Minute
	refreshLifetime   = 30 * 24 * time.Hour
	maxOAuthBody      = 16 << 10
	maxSignedPayload  = 8 << 10
)

var (
	errDisabled           = errors.New("automation is disabled")
	errShortSessionSecret = errors.New("automation requires a session secret at least 32 bytes long")
	errInvalidAuth        = errors.New("the automation credential is invalid or expired")
	errLoginNeeded        = errors.New("a browser sign-in is required")
)

type instance struct {
	origin string
	secret string
}

func loadInstance(ctx context.Context) (instance, error) {
	setting, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyAutomationPublicURL)
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && strings.TrimSpace(setting.Value) == "" {
		return instance{}, errDisabled
	}
	if err != nil {
		return instance{}, err
	}
	origin, err := automationcontract.HTTPOrigin(setting.Value)
	if err != nil {
		return instance{}, err
	}
	secret := config.Config.App.SessionSecret
	if len(secret) < credential.MinSessionSecretBytes {
		return instance{}, errShortSessionSecret
	}
	return instance{origin: origin, secret: secret}, nil
}

func (site instance) id() string {
	return "of_" + site.sign("automation-instance", site.origin)[:22]
}

func (site instance) clientName() string {
	return "openflare-" + site.sign("automation-instance", site.origin)[:8]
}

func (site instance) mcpResource() string { return site.origin + automationcontract.MCPPath }

func (site instance) apiResource() string {
	return site.origin + config.Config.App.APIPrefix + automationcontract.APISuffix
}

func (site instance) clientResource(clientID string) string {
	if clientID == cliClientID {
		return site.apiResource()
	}
	return site.mcpResource()
}

func (site instance) sign(purpose, input string) string {
	mac := hmac.New(sha256.New, []byte(site.secret))
	mac.Write([]byte(purpose))
	mac.Write([]byte{0})
	mac.Write([]byte(input))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (site instance) pack(purpose string, payload any) (string, error) {
	content, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(content)
	return encoded + "." + site.sign(purpose, encoded), nil
}

func (site instance) unpack(purpose, value string, dest any) bool {
	if len(value) > maxSignedPayload {
		return false
	}
	payload, signature, ok := strings.Cut(value, ".")
	if !ok || !hmac.Equal([]byte(site.sign(purpose, payload)), []byte(signature)) {
		return false
	}
	content, err := base64.RawURLEncoding.DecodeString(payload)
	return err == nil && json.Unmarshal(content, dest) == nil
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func randomCredential(prefix string) string {
	return prefix + base64.RawURLEncoding.EncodeToString(randBytes())
}

func randBytes() []byte {
	const tokenSize = 32
	value := make([]byte, tokenSize)
	if _, err := rand.Read(value); err != nil {
		panic(err)
	}
	return value
}

type identity struct {
	userID     uint64
	username   string
	grantID    string
	scope      string
	instanceID string
}

func (actor identity) permits(scope string) bool {
	return slices.Contains(strings.Fields(actor.scope), scope)
}

var availableScopes = sync.OnceValue(func() []string {
	var scopes []string
	for _, operation := range automationcontract.Operations() {
		scopes = append(scopes, operation.Scope)
		scopes = append(scopes, operation.Requires...)
	}
	slices.Sort(scopes)
	return slices.Compact(scopes)
})

var personalAccessScopes = sync.OnceValue(func() string {
	scopes := slices.DeleteFunc(slices.Clone(availableScopes()), func(scope string) bool {
		return !strings.HasSuffix(scope, ":read")
	})
	return strings.Join(scopes, " ")
})

func validAdmin(ctx context.Context, userID uint64) (cpidentity.User, error) {
	user, err := cpidentity.GetActiveUserByID(db.WithPrimaryReads(ctx), userID)
	if err != nil {
		return cpidentity.User{}, err
	}
	if !user.IsAdmin || user.Username == "system" {
		return cpidentity.User{}, errInvalidAuth
	}
	return user, nil
}

func resolveBrowserAdmin(c *gin.Context, onLoginNeeded, onForbidden func(), onInternal func(error)) (cpidentity.User, bool) {
	user, err := browserAdmin(c)
	switch {
	case err == nil:
		return user, true
	case errors.Is(err, errLoginNeeded):
		onLoginNeeded()
	case isInvalidCredential(err):
		onForbidden()
	default:
		onInternal(err)
	}
	return cpidentity.User{}, false
}

func browserAdminError(err error, onLoginNeeded, onForbidden func(), onInternal func(error)) {
	switch {
	case errors.Is(err, errLoginNeeded):
		onLoginNeeded()
	case isInvalidCredential(err):
		onForbidden()
	default:
		onInternal(err)
	}
}

func browserAdmin(c *gin.Context) (cpidentity.User, error) {
	if c.GetHeader("Authorization") != "" || c.GetHeader("X-Access-Token") != "" {
		return cpidentity.User{}, errInvalidAuth
	}
	if oauth.GetUserIDFromContext(c) == 0 {
		return cpidentity.User{}, errLoginNeeded
	}
	account, err := oauth.GetUserFromRequest(c)
	if err != nil {
		return cpidentity.User{}, errLoginNeeded
	}
	user, err := validAdmin(c.Request.Context(), account.ID)
	if err == nil && user.Password != account.Password {
		return cpidentity.User{}, errInvalidAuth
	}
	return user, err
}

func authenticate(request *http.Request, site instance, resource string) (identity, error) {
	headers := request.Header.Values("Authorization")
	if len(headers) != 1 {
		return identity{}, errInvalidAuth
	}
	fields := strings.Fields(headers[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return identity{}, errInvalidAuth
	}
	ctx := request.Context()
	if strings.HasPrefix(fields[1], "at_") {
		return authenticatePersonalAccessToken(ctx, site, resource, fields[1])
	}
	grant, err := automationGrant(ctx, site, fields[1])
	if err != nil {
		return identity{}, err
	}
	if !grant.GetGrantedAudience().Has(resource) {
		return identity{}, errInvalidAuth
	}
	user, err := oauthSubject(ctx, grant.GetSession())
	if err != nil {
		return identity{}, err
	}
	return identity{userID: user.ID, username: user.Username, grantID: grant.GetID(), scope: strings.Join(grant.GetGrantedScopes(), " "), instanceID: site.id()}, nil
}

func authenticatePersonalAccessToken(ctx context.Context, site instance, resource, token string) (identity, error) {
	if resource != site.mcpResource() {
		return identity{}, errInvalidAuth
	}
	tokenHash := cpidentity.HashToken(token)
	tokenRecord, err := cpidentity.GetAccessTokenByHash(ctx, tokenHash)
	if err != nil {
		return identity{}, err
	}
	user, err := cpidentity.GetActiveUserByID(db.WithPrimaryReads(ctx), tokenRecord.UserID)
	if err != nil {
		return identity{}, err
	}
	if !tokenRecord.IsAdmin || !user.IsAdmin || user.Username == "system" {
		return identity{}, errInvalidAuth
	}
	return identity{
		userID: user.ID, username: user.Username, grantID: "access-token:" + strconv.FormatUint(tokenRecord.ID, 10),
		scope: personalAccessScopes(), instanceID: site.id(),
	}, nil
}

func automationGrant(ctx context.Context, site instance, token string) (fosite.Requester, error) {
	provider := site.oauthProvider("")
	tokenType, session, err := provider.IntrospectToken(ctx, token, fosite.AccessToken, &fosite.DefaultSession{})
	if errors.Is(err, fosite.ErrServerError) {
		return nil, err
	}
	if err != nil || tokenType != fosite.AccessToken {
		return nil, errInvalidAuth
	}
	return session, nil
}

func isInvalidCredential(err error) bool {
	return errors.Is(err, errInvalidAuth) || errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, fosite.ErrNotFound)
}
