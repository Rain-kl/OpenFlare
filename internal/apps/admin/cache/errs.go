// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cache

import (
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errUpdateCacheConfigFailed = "Failed to update cache configuration"
	errClearCacheFailed        = "Failed to clear cache"
)

type apiError struct {
	status int
	msg    string
	err    error
}

func (e *apiError) Error() string {
	return e.msg
}

func (e *apiError) Unwrap() error {
	return e.err
}

func abortCacheError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		if apiErr.err != nil {
			logger.ErrorF(c.Request.Context(), "[Cache] %s: %v", apiErr.msg, apiErr.err)
		}
		response.AbortWithError(c, apiErr.status, apiErr.msg)
		return
	}
	logger.ErrorF(c.Request.Context(), "[Cache] unexpected error: %v", err)
	response.AbortInternal(c, errUpdateCacheConfigFailed)
}
