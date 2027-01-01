// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// OAuth 认证相关错误消息
const (
	errInvalidState                     = "Invalid login request"
	errSiteAuthDenied                   = "access denied; sign in again with an authorized account"
	errSiteAuthUnavailable              = "site authentication is unavailable; try again later"
	errIDTokenVerifyFailed              = "ID token verification failed" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errIDTokenVerifyFailedFormat        = "%s: %w"
	errNonceMismatch                    = "nonce mismatch; possible replay attack"
	errNoActiveAuthSource               = "no available authentication source is configured"
	errServerAddressMissing             = "server address (server_address) is not configured; configure it in system settings and try again"
	errAuthSourceRequired               = "authentication source must not be empty"
	errAuthSourceNotFound               = "authentication source not found"
	errDiscoveryURLRequired             = "OIDC authentication sources require a Discovery URL"
	errUsernameGenerateFailed           = "unable to generate an available username"
	errUsernameFromSourceFailed         = "unable to get username from authentication source"
	errAuthSourceDisabled               = "Authentication source is disabled"
	errInvalidExternalAccountBindingID  = "Invalid account binding ID"
	ErrTokenAuthNotAllowed              = "This endpoint does not allow access-token authentication" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errOAuthStateRateLimited            = "too many login requests; please try again later"
	errOAuthStateSaveFailed             = "failed to store OAuth login state"
	errOAuthAuthorizeURLFailed          = "failed to build OAuth authorization URL"
	errOAuthExchangeFailed              = "failed to authenticate with authentication source"
	errOAuthInvalidRequest              = "invalid OAuth callback request"
	errOAuthSessionInvalid              = "invalid session context"
	errOAuthSessionMismatch             = "session mismatch for oauth state"
	errOAuthBindUserMismatch            = "user context mismatch for oauth binding"
	errOAuthSessionSaveFailed           = "failed to persist login session"
	errOAuthLogoutFailed                = "failed to clear login session"
	errOAuthUserLoadFailed              = "failed to load user profile"
	errOAuthUserCreateFailed            = "failed to create user account"
	errOAuthExternalAccountsLoadFailed  = "failed to list external accounts"
	errOAuthExternalAccountBindFailed   = "failed to bind external account"
	errOAuthExternalAccountAlreadyBound = "this external account is bound to another user"
	errOAuthExternalAccountDeleteFailed = "failed to delete external account binding"
)

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, message: msg}
}

func unauthorizedError(msg string) error {
	return &apiError{status: http.StatusUnauthorized, message: msg}
}

func internalError(msg string) error {
	return &apiError{status: http.StatusInternalServerError, message: msg}
}

func abortOAuthError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		response.AbortWithError(c, apiErr.status, apiErr.message)
		return
	}
	response.AbortInternal(c, errOAuthExchangeFailed)
}
