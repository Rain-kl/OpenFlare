// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package httpx

import (
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const errInvalidRequest = "invalid request"

// AbortNotFoundIfMissing maps gorm.ErrRecordNotFound to 404; other errors to a sanitized 400.
func AbortNotFoundIfMissing(c *gin.Context, err error, notFoundMsg string) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.AbortNotFound(c, notFoundMsg)
		return true
	}
	logger.WarnF(c.Request.Context(), "[HTTPX] request failed: %v", err)
	response.AbortBadRequest(c, errInvalidRequest)
	return true
}

// AbortBadRequestOnError writes a sanitized 400 for any non-nil error.
func AbortBadRequestOnError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	logger.WarnF(c.Request.Context(), "[HTTPX] bad request: %v", err)
	response.AbortBadRequest(c, errInvalidRequest)
	return true
}
