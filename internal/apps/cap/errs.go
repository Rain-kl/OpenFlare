// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package cap 提供人机验证中间件
package cap

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const (
	errCapTokenMissing          = "CAPTCHA verification failed: missing verification credential" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errCapTokenInvalidOrExpired = "CAPTCHA verification failed or expired; please try again"     //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errCapNotConfigured         = "CAPTCHA service is not configured"
	errCapInvalidParams         = "invalid parameters"
	errCapChallengeFailed       = "failed to generate CAPTCHA challenge"
	errCapRedeemFailed          = "failed to redeem CAPTCHA challenge"
)

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, message: msg}
}

func internalError(msg string) error {
	return &apiError{status: http.StatusInternalServerError, message: msg}
}

func abortCapError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		response.AbortWithError(c, apiErr.status, apiErr.message)
		return
	}
	response.AbortInternal(c, errCapChallengeFailed)
}
