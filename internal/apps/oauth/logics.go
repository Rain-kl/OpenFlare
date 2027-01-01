// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"

	"github.com/Rain-kl/OpenFlare/internal/shared"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

// ExternalAccountView exposes identity.ExternalAccountView for Swagger schema generation.
type ExternalAccountView = identity.ExternalAccountView // @name model.ExternalAccountView

type oauthCallbackOutcome struct {
	Result       OAuthCallbackResult
	LoggedInUser *identity.User
	SourceName   string
	ExternalSub  string
}

func normalizeOAuthPurpose(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), OAuthPurposeBind) {
		return OAuthPurposeBind
	}
	return OAuthPurposeLogin
}

func prepareOAuthAuthorize(ctx context.Context, sourceName, purpose string, userID uint64) (*identity.AuthSource, string, error) {
	if !isOIDCLoginEnabled(ctx) {
		return nil, "", badRequestError(errAuthSourceDisabled)
	}

	source, err := resolveAuthSource(ctx, sourceName)
	if err != nil {
		return nil, "", err
	}
	if !source.IsActive {
		return nil, "", badRequestError(errAuthSourceDisabled)
	}

	normalizedPurpose := normalizeOAuthPurpose(purpose)
	if normalizedPurpose == OAuthPurposeBind && userID == 0 {
		return nil, "", unauthorizedError(shared.UnAuthorized)
	}
	return source, normalizedPurpose, nil
}

func createOAuthAuthorizeURL(ctx context.Context, source *identity.AuthSource, redirectURL string, payload oauthStatePayload) (string, error) {
	if db.Redis == nil {
		logger.ErrorF(ctx, "[OAuth] Redis client is nil while creating OAuth state")
		return "", internalError(errOAuthStateSaveFailed)
	}

	if err := reserveOAuthStateSlot(ctx, payload.SessionHash, payload.Purpose); err != nil {
		return "", err
	}

	state := uuid.NewString()
	payload.SourceName = source.Name
	payload.CodeVerifier = oauth2.GenerateVerifier()
	payloadValue, err := encodeOAuthStatePayload(payload)
	if err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to encode OAuth state payload: %v", err)
		return "", internalError(errOAuthStateSaveFailed)
	}

	stateKey := db.PrefixedKey(fmt.Sprintf(OAuthStateCacheKeyFormat, state))
	if err := db.Redis.Set(ctx, stateKey, payloadValue, OAuthStateCacheKeyExpiration).Err(); err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to store OAuth state in Redis: %v", err)
		return "", internalError(errOAuthStateSaveFailed)
	}

	authorizeURL, err := buildAuthorizeURL(ctx, source, redirectURL, state, payload.CodeVerifier)
	if err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			return "", apiErr
		}
		logger.ErrorF(ctx, "[OAuth] Failed to build authorization URL for source %s: %v", source.Name, err)
		return "", badRequestError(errOAuthAuthorizeURLFailed)
	}
	return authorizeURL, nil
}

func reserveOAuthStateSlot(ctx context.Context, sessionHash, purpose string) error {
	if db.Redis == nil || sessionHash == "" {
		return nil
	}
	key := db.PrefixedKey(fmt.Sprintf(oauthStateLimitKeyFormat, sessionHash))
	n, err := db.Redis.Incr(ctx, key).Result()
	if err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to increment state rate-limit counter: %v", err)
		return internalError(errOAuthStateSaveFailed)
	}
	if n == 1 {
		if expireErr := db.Redis.Expire(ctx, key, OAuthStateCacheKeyExpiration).Err(); expireErr != nil {
			logger.WarnF(ctx, "[OAuth] Failed to set expiration on state rate-limit key: %v", expireErr)
		}
	}
	if n > oauthStateLimitMax {
		if purpose == oauthPurposeSite {
			return &apiError{status: http.StatusTooManyRequests, message: errOAuthStateRateLimited}
		}
		return badRequestError(errOAuthStateRateLimited)
	}
	return nil
}

func consumeOAuthState(ctx context.Context, state string) (oauthStatePayload, error) {
	if db.Redis == nil {
		logger.ErrorF(ctx, "[OAuth] Redis client is nil during callback state verification")
		return oauthStatePayload{}, internalError(errOAuthExchangeFailed)
	}

	stateKey := db.PrefixedKey(fmt.Sprintf(OAuthStateCacheKeyFormat, state))
	payloadRaw, err := db.Redis.GetDel(ctx, stateKey).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			logger.WarnF(ctx, "[OAuth] Failed to read OAuth state from Redis: %v", err)
		}
		return oauthStatePayload{}, badRequestError(errInvalidState)
	}
	payload, err := decodeOAuthStatePayload(payloadRaw)
	if err != nil {
		logger.WarnF(ctx, "[OAuth] Invalid OAuth state payload format: %v", err)
		return oauthStatePayload{}, badRequestError(errInvalidState)
	}
	if payload.CodeVerifier == "" {
		return oauthStatePayload{}, badRequestError(errInvalidState)
	}
	return payload, nil
}

func processOAuthCallback(ctx context.Context, req CallbackRequest, currentUserID uint64, sessionToken string) (*oauthCallbackOutcome, error) {
	payload, err := consumeOAuthState(ctx, req.State)
	if err != nil {
		return nil, err
	}

	if payload.Purpose != OAuthPurposeLogin && payload.Purpose != OAuthPurposeBind {
		return nil, badRequestError(errInvalidState)
	}
	if payload.Purpose == OAuthPurposeBind && currentUserID == 0 {
		return nil, unauthorizedError(shared.UnAuthorized)
	}
	if sessionToken == "" {
		return nil, badRequestError(errOAuthSessionInvalid)
	}
	if hashSessionToken(sessionToken) != payload.SessionHash {
		return nil, badRequestError(errOAuthSessionMismatch)
	}
	if payload.Purpose == OAuthPurposeBind && currentUserID != payload.UserID {
		return nil, badRequestError(errOAuthBindUserMismatch)
	}

	if !isOIDCLoginEnabled(ctx) {
		return nil, badRequestError(errAuthSourceDisabled)
	}
	source, err := resolveAuthSource(ctx, payload.SourceName)
	if err != nil {
		return nil, err
	}
	if !source.IsActive {
		return nil, badRequestError(errAuthSourceDisabled)
	}

	redirectURL, err := getFrontendLoginRedirectURL(ctx)
	if err != nil {
		return nil, err
	}

	userInfo, err := buildOAuthUserInfo(ctx, source, req.Code, req.State, redirectURL, payload.CodeVerifier)
	if err != nil {
		logger.ErrorF(ctx, "[OAuth] OAuth code exchange or ID token verification failed (source=%s): %v", source.Name, err)
		return nil, internalError(errOAuthExchangeFailed)
	}
	if err := normalizeOAuthUserInfo(userInfo); err != nil {
		return nil, badRequestError(errUsernameFromSourceFailed)
	}
	if userInfo.Sub == "" {
		userInfo.Sub = userInfo.Username
	}

	if payload.Purpose == OAuthPurposeBind {
		return completeCallbackBind(ctx, source, userInfo, currentUserID)
	}
	return completeCallbackLogin(ctx, source, userInfo)
}

func completeCallbackBind(ctx context.Context, source *identity.AuthSource, userInfo *identity.OAuthUserInfo, userID uint64) (*oauthCallbackOutcome, error) {
	if userID == 0 {
		return nil, unauthorizedError(shared.UnAuthorized)
	}
	user, err := identity.GetUserByID(db.WithPrimaryReads(ctx), userID)
	if err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to load user %d for external account bind: %v", userID, err)
		return nil, internalError(errOAuthUserLoadFailed)
	}
	if !user.IsActive || user.Username == systemUsername {
		return nil, unauthorizedError(shared.UnAuthorized)
	}
	if err := bindExternalAccountSafe(ctx, source.ID, user.ID, userInfo); err != nil {
		return nil, err
	}

	user.LastLoginAt = time.Now()
	if err := identity.UpdateUserLastLoginAt(ctx, user.ID, user.LastLoginAt); err != nil {
		logger.WarnF(ctx, "[OAuth] Failed to update last_login_at on bind for user %d: %v", user.ID, err)
	}

	return &oauthCallbackOutcome{
		Result: buildCallbackResult(&user, "bound"),
	}, nil
}

func completeCallbackLogin(ctx context.Context, source *identity.AuthSource, userInfo *identity.OAuthUserInfo) (*oauthCallbackOutcome, error) {
	var (
		user         identity.User
		isRegistered bool
	)

	account, err := identity.FindExternalAccount(ctx, source.ID, userInfo.Sub)
	switch {
	case err == nil:
		loaded, loadErr := identity.GetUserByID(db.WithPrimaryReads(ctx), account.UserID)
		if loadErr != nil {
			logger.ErrorF(ctx, "[OAuth] Failed to load user %d for external account %s: %v", account.UserID, userInfo.Sub, loadErr)
			return nil, internalError(errOAuthUserLoadFailed)
		}
		user = loaded
	case errors.Is(err, gorm.ErrRecordNotFound):
		newUser, registered, regErr := registerOAuthUser(ctx, source, userInfo)
		if regErr != nil {
			return nil, regErr
		}
		if !registered {
			return &oauthCallbackOutcome{
				Result: buildCallbackResult(nil, "need_bind"),
			}, nil
		}
		user = newUser
		isRegistered = true
	default:
		logger.ErrorF(ctx, "[OAuth] Failed to look up external account (source=%d, sub=%s): %v", source.ID, userInfo.Sub, err)
		return nil, internalError(errOAuthExchangeFailed)
	}

	if !user.IsActive || user.Username == systemUsername {
		return nil, unauthorizedError(shared.UnAuthorized)
	}

	user.LastLoginAt = time.Now()
	if err := identity.UpdateUserLastLoginAt(ctx, user.ID, user.LastLoginAt); err != nil {
		logger.WarnF(ctx, "[OAuth] Failed to update last_login_at on login for user %d: %v", user.ID, err)
	}

	result := buildCallbackResult(&user, "logged_in")
	_ = isRegistered
	return &oauthCallbackOutcome{
		Result:       result,
		LoggedInUser: &user,
		SourceName:   source.Name,
		ExternalSub:  userInfo.Sub,
	}, nil
}

func registerOAuthUser(ctx context.Context, source *identity.AuthSource, userInfo *identity.OAuthUserInfo) (identity.User, bool, error) {
	registrationEnabled, regErr := settings.GetBoolByKey(ctx, model.ConfigKeyRegistrationEnabled)
	if regErr != nil {
		if !errors.Is(regErr, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[OAuth] Failed to read %s, defaulting to disabled: %v", model.ConfigKeyRegistrationEnabled, regErr)
		}
		registrationEnabled = false
	}

	if !registrationEnabled {
		return identity.User{}, false, nil
	}

	username, uniqueErr := uniqueUsername(ctx, userInfo.Username)
	if uniqueErr != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to generate unique username for %q: %v", userInfo.Username, uniqueErr)
		return identity.User{}, false, internalError(errUsernameGenerateFailed)
	}
	userInfo.Username = username

	var user identity.User
	if err := identity.CreateUserFromOAuth(ctx, &user, userInfo); err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to create OAuth user %q: %v", userInfo.Username, err)
		return identity.User{}, false, internalError(errOAuthUserCreateFailed)
	}
	if err := bindExternalAccountSafe(ctx, source.ID, user.ID, userInfo); err != nil {
		return identity.User{}, false, err
	}

	return user, true, nil
}

func bindExternalAccountSafe(ctx context.Context, sourceID, userID uint64, userInfo *identity.OAuthUserInfo) error {
	err := identity.BindExternalAccount(ctx, &identity.ExternalAccount{
		AuthSourceID:     sourceID,
		UserID:           userID,
		ExternalID:       userInfo.Sub,
		ExternalUsername: userInfo.Username,
		Email:            userInfo.Email,
	})
	if err == nil {
		return nil
	}
	logger.WarnF(ctx, "[OAuth] BindExternalAccount failed (source=%d, user=%d): %v", sourceID, userID, err)
	if strings.Contains(err.Error(), "bound to another user") {
		return badRequestError(errOAuthExternalAccountAlreadyBound)
	}
	return badRequestError(errOAuthExternalAccountBindFailed)
}

func listUserExternalAccounts(ctx context.Context, userID uint64) ([]identity.ExternalAccountView, error) {
	if userID == 0 {
		return nil, unauthorizedError(shared.UnAuthorized)
	}
	accounts, err := identity.ListExternalAccountsByUserID(ctx, userID)
	if err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to list external accounts for user %d: %v", userID, err)
		return nil, internalError(errOAuthExternalAccountsLoadFailed)
	}
	return accounts, nil
}

func deleteUserExternalAccount(ctx context.Context, bindingID, userID uint64) error {
	if userID == 0 {
		return unauthorizedError(shared.UnAuthorized)
	}
	if err := identity.DeleteExternalAccountForUser(ctx, bindingID, userID); err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to delete external account binding %d for user %d: %v", bindingID, userID, err)
		return badRequestError(errOAuthExternalAccountDeleteFailed)
	}
	return nil
}
