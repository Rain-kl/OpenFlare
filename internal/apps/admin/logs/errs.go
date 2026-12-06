// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logs

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errLogStorageDisabled     = "Log storage is disabled; access logs cannot be retrieved"
	errAnalyticsDisabled      = "Log storage is disabled; analytics are unavailable"
	errInvalidTimeRange       = "Invalid start_time or end_time format"
	errQueryAccessUsersFailed = "Failed to query user information"
	errQueryAccessLogsFailed  = "Failed to query access logs"
	errQueryTrendsFailed      = "Failed to query access trends"
	errQueryBrowserDistFailed = "Failed to query browser distribution"
	errQueryTopUsersFailed    = "Failed to query active users"
	errInvalidLogsCursor      = "Invalid cursor parameter"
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

func newBadRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, msg: msg}
}

func newInternalError(msg string, err error) error {
	return &apiError{status: http.StatusInternalServerError, msg: msg, err: err}
}

func abortLogsError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		if apiErr.err != nil {
			logger.ErrorF(c.Request.Context(), "[Logs] %s: %v", apiErr.msg, apiErr.err)
		}
		response.AbortWithError(c, apiErr.status, apiErr.msg)
		return
	}
	logger.ErrorF(c.Request.Context(), "[Logs] unexpected error: %v", err)
	response.AbortInternal(c, errQueryAccessLogsFailed)
}
