// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const siteTicketTTL = time.Minute

var siteDenied = &apiError{status: http.StatusForbidden, message: errSiteAuthDenied}

type siteAuthStart struct {
	RouteID   uint   `form:"route_id" binding:"required"`
	Host      string `form:"host" binding:"required"`
	Port      int    `form:"port"`
	Challenge string `form:"challenge" binding:"required,len=64,hexadecimal"`
	Timestamp int64  `form:"ts" binding:"required"`
	Signature string `form:"sig" binding:"required,len=64,hexadecimal"`
	Next      string `form:"next" binding:"required,max=8192"`
}

// SiteTicketRequest proves possession of both the Edge route key and the browser verifier.
type SiteTicketRequest struct {
	RouteID  uint   `json:"route_id" binding:"required"`
	Host     string `json:"host" binding:"required"`
	Port     int    `json:"port,omitempty"`
	Ticket   string `json:"ticket" binding:"required,len=64,hexadecimal"`
	Verifier string `json:"verifier" binding:"required,len=64,hexadecimal"`
	Proof    string `json:"proof" binding:"required,len=64,hexadecimal"`
}

func siteAuthority(host string, port int) (string, bool) {
	if port == 0 {
		return host, true
	}
	if port < 1 || port > 65535 || port == 443 {
		return "", false
	}
	return fmt.Sprintf("%s:%d", host, port), true
}

type siteClaims struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
}

func (claims siteClaims) allowed(route *site.ProxyRoute) bool {
	if strings.TrimSpace(claims.Subject) == "" {
		return false
	}
	var subjects, emails []string
	if json.Unmarshal([]byte(route.SiteOIDCSubjects), &subjects) != nil || subjects == nil ||
		json.Unmarshal([]byte(route.SiteOIDCEmails), &emails) != nil || emails == nil {
		return false
	}
	return len(subjects) == 0 && len(emails) == 0 || slices.Contains(subjects, claims.Subject) ||
		claims.EmailVerified && claims.Email != "" && slices.Contains(emails, strings.ToLower(claims.Email))
}

func siteAuthError(ctx context.Context, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, redis.Nil) {
		return siteDenied
	}
	logger.ErrorF(ctx, "[SiteAuth] Unable to load or persist site authorization: %v", err)
	return internalError(errSiteAuthUnavailable)
}

func siteProof(key, message string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

type siteAuthorization struct {
	route    *site.ProxyRoute
	source   *identity.AuthSource
	callback string
}

// Revalidate the signed route and current policy at each hop. A key rotation also
// invalidates an unfinished OIDC flow, not just the Cookies issued by Edge.
func authorizeSite(ctx context.Context, id uint, host, message, proof string) (*siteAuthorization, error) {
	if db.Redis == nil {
		logger.ErrorF(ctx, "[SiteAuth] Redis client is nil during site authorization")
		return nil, internalError(errSiteAuthUnavailable)
	}
	normalized, err := routeidentity.NormalizeDomain(host)
	if err != nil || host != normalized || strings.HasPrefix(host, "*.") {
		return nil, siteDenied
	}
	ctx = db.WithPrimaryReads(ctx)
	route, err := site.GetProxyRouteByID(ctx, id)
	if err != nil {
		return nil, siteAuthError(ctx, err)
	}
	if !route.Enabled || !route.EnableHTTPS || route.BasicAuthEnabled || route.SiteAuthTTLHours <= 0 ||
		route.SiteOIDCSourceID == 0 || len(route.SiteAuthKey) != 64 || !hmac.Equal([]byte(proof), []byte(siteProof(route.SiteAuthKey, message))) {
		return nil, siteDenied
	}
	domains, err := site.ListZoneDomainsByRouteID(ctx, id)
	if err != nil {
		return nil, siteAuthError(ctx, err)
	}
	_, suffix, _ := strings.Cut(host, ".")
	if !slices.ContainsFunc(domains, func(d site.ZoneDomain) bool { return d.Domain == host || d.Domain == "*."+suffix }) {
		return nil, siteDenied
	}
	return loadSiteAuthorization(ctx, route)
}

func loadSiteAuthorization(ctx context.Context, route *site.ProxyRoute) (*siteAuthorization, error) {
	values, err := settings.PrimaryValues(ctx, []string{model.ConfigKeyServerAddress})
	if err != nil {
		return nil, siteAuthError(ctx, err)
	}
	origin, err := edgeconfig.SiteOIDCOrigin(values[model.ConfigKeyServerAddress])
	if err != nil {
		return nil, siteAuthError(ctx, err)
	}
	source, err := identity.GetAuthSourceByID(ctx, route.SiteOIDCSourceID)
	if err != nil {
		return nil, siteAuthError(ctx, err)
	}
	if !source.IsActive || source.Type != identity.AuthSourceTypeOIDC || !strings.HasPrefix(route.SiteOIDCIssuer, "https://") ||
		NormalizeOIDCIssuer(source.OpenIDDiscoveryURL) != route.SiteOIDCIssuer {
		return nil, siteDenied
	}
	return &siteAuthorization{route: route, source: source, callback: origin + config.Config.App.APIPrefix + "/v1/site-auth/callback"}, nil
}

func (req siteAuthStart) authorize(ctx context.Context) (*siteAuthorization, error) {
	authority, ok := siteAuthority(req.Host, req.Port)
	if !ok {
		return nil, siteDenied
	}
	message := fmt.Sprintf("site-access:%d:%s:%s:%d:%s", req.RouteID, authority, req.Challenge, req.Timestamp, req.Next)
	return authorizeSite(ctx, req.RouteID, req.Host, message, req.Signature)
}

func startSiteAuth(ctx context.Context, req siteAuthStart, browser string) (string, error) {
	now := time.Now().Unix()
	next, err := url.ParseRequestURI(req.Next)
	if req.Timestamp < now-60 || req.Timestamp > now+60 || err != nil || next.IsAbs() ||
		!strings.HasPrefix(req.Next, "/") || strings.HasPrefix(next.Path, "//") || strings.ContainsAny(next.Path, "\\\r\n\x00") {
		return "", siteDenied
	}
	auth, err := req.authorize(ctx)
	if err != nil {
		return "", err
	}
	return createOAuthAuthorizeURL(ctx, auth.source, auth.callback, oauthStatePayload{
		Purpose: oauthPurposeSite, SessionHash: hashSessionToken(browser), Site: &req,
	})
}

func siteRedeemMessage(routeID uint, authority, ticket string) string {
	return fmt.Sprintf("site-redeem:%d:%s:%s", routeID, authority, ticket)
}

// The proof commits to the ticket, host, optional HTTPS port, rule and key generation.
// A different browser cannot even consume the legitimate browser's one-time Redis entry.
func siteTicketKey(proof, challenge string) string {
	return db.PrefixedKey("oauth:site-ticket:" + proof + ":" + challenge)
}

func completeSiteAuth(ctx context.Context, state, code, browser string) (string, error) {
	if state == "" || code == "" || browser == "" {
		return "", siteDenied
	}
	payload, err := consumeOAuthState(ctx, state)
	if err != nil {
		return "", err
	}
	req := payload.Site
	if payload.Purpose != oauthPurposeSite || req == nil || payload.SessionHash != hashSessionToken(browser) {
		return "", siteDenied
	}
	authority, ok := siteAuthority(req.Host, req.Port)
	if !ok {
		return "", siteDenied
	}
	auth, err := req.authorize(ctx)
	if err != nil {
		return "", err
	}
	var claims siteClaims
	if err := exchangeOIDCClaims(ctx, auth.source, code, state, auth.callback, payload.CodeVerifier, &claims); err != nil {
		logger.WarnF(ctx, "[SiteAuth] OIDC verification failed for source %d: %T", auth.source.ID, err)
		return "", siteDenied
	}
	if !claims.allowed(auth.route) {
		return "", siteDenied
	}
	var random [32]byte
	rand.Read(random[:])
	ticket := hex.EncodeToString(random[:])
	proof := siteProof(auth.route.SiteAuthKey, siteRedeemMessage(req.RouteID, authority, ticket))
	if err := db.Redis.Set(ctx, siteTicketKey(proof, req.Challenge), req.Next, siteTicketTTL).Err(); err != nil {
		return "", siteAuthError(ctx, err)
	}
	return "https://" + authority + "/.openflare/site-auth?ticket=" + ticket, nil
}

func redeemSiteTicket(ctx context.Context, req SiteTicketRequest) (string, error) {
	authority, ok := siteAuthority(req.Host, req.Port)
	if !ok {
		return "", siteDenied
	}
	message := siteRedeemMessage(req.RouteID, authority, req.Ticket)
	if _, err := authorizeSite(ctx, req.RouteID, req.Host, message, req.Proof); err != nil {
		return "", err
	}
	next, err := db.Redis.GetDel(ctx, siteTicketKey(req.Proof, hashSessionToken(req.Verifier))).Result()
	if err != nil {
		return "", siteAuthError(ctx, err)
	}
	return next, nil
}
