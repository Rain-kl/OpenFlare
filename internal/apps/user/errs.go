// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package user

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const (
	errBindParamsFailed          = "Failed to bind parameters"
	errInvalidParams             = "invalid parameters"
	errPasswordLoginDisabled     = "Password login is disabled by the administrator" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errUsernameOrPasswordWrong   = "Incorrect username or password"                  //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errLoginEmailMissing         = "This account has no email address; contact an administrator to bind an email before signing in"
	errNeedEmailCodePrefix       = "need_email_code:"
	errEmailCodeInvalidOrExpired = "verification code is incorrect or expired"
	errSaveSessionFailed         = "Unable to save session; please try again"
	errRegistrationDisabled      = "Registration is disabled by the administrator"
	errPasswordTooShort          = "password must contain at least 8 characters" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errEmailOrCodeRequired       = "email address or verification code is missing"
	errNewPasswordTooShort       = "New password must contain at least 8 characters" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errLoginRequired             = "Please sign in first"
	errUserNotFound              = "user was not found"
	errOldPasswordIncorrect      = "current password is incorrect"                //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errPasswordEncryptFailed     = "password encryption failed; please try again" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errEmailRequired             = "email address must not be empty"
	errUnsupportedEmailScene     = "Unsupported verification scenario"
	errEmailAlreadyRegistered    = "email address is already registered"
	errEmailCodeCooldown         = "verification codes are being requested too frequently; try again later"
	errLoginRateLimited          = "Too many login attempts; try again later"
	errEmailFormatInvalid        = "invalid email address format"
	errEmailAlreadyBound         = "this email address is bound to another account"
	errRenderEmailTemplateFailed = "failed to render verification email template: %w"
	errEmailTemplateUnavailable  = "verification email template is unavailable"
	errGenerateEmailCodeFailed   = "failed to generate verification code; please try again"
	errDispatchEmailTaskFailed   = "failed to enqueue verification email task; please try again"
	errTokenNameRequired         = "Token name must not be empty"                                        //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errAccessTokenLimitReached   = "Maximum number of access tokens reached"                             //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errGenerateTokenFailed       = "failed to generate token"                                            //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errInvalidTokenID            = "Invalid token ID"                                                    //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errTokenNotFoundOrForbidden  = "token was not found or access is not permitted"                      //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errAdminTokenRequiresAdmin   = "Only administrators can create tokens with administrator privileges" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errTaskPayloadRequired       = "task parameters must not be empty"
	errInvalidJSONFormat         = "invalid JSON format: %w"
	errEmailTaskFieldsRequired   = "to, subject and body must not be empty"
	errParseEmailPayloadFailed   = "failed to parse email parameters: %w"
	errSMTPConfigIncomplete      = "system SMTP configuration is incomplete"
	errSendMailFailed            = "failed to send email: %w"
	errUpdateLastLoginFailed     = "Failed to update last login time; please try again later"
	errUpdatePasswordFailed      = "failed to update password; please try again later"
	errUpdateProfileFailed       = "failed to update user profile; please try again later"
	errRegisterDuplicateUser     = "username or email address is already in use"
	errRegisterFailed            = "registration failed; please try again later"
	errEmailCheckFailed          = "failed to validate email availability"
	errListTokensFailed          = "failed to get token list; please try again later"
	errCountTokensFailed         = "failed to count tokens; please try again later"
	errCreateTokenFailed         = "failed to create token; please try again later"
	errDeleteTokenFailed         = "failed to delete token; please try again later"
	errRotateTokenFailed         = "failed to rotate token; please try again later"
	errLoadVersionNoticesFailed  = "failed to load version notices"
	errInvalidVersionNotice      = "invalid version notice selection"
	errVersionConsentRequired    = "please confirm acceptance before continuing"
	errVersionNoticeNotFound     = "version notice was not found"
	errVersionNoticeForbidden    = "administrator permission is required for this notice"
	errConfirmVersionNotice      = "failed to confirm version notices"
	errInternalServer            = "Internal server error"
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

func abortUserError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		response.AbortWithError(c, apiErr.status, apiErr.message)
		return
	}
	response.AbortInternal(c, errInternalServer)
}
