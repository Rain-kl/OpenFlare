// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package status

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errLogStorageInitFailed    = "Failed to initialize log storage"
	errLogDatabaseStatusFailed = "Failed to get log database status"
	errDBExportCreateTemp      = "Unable to create database export file"
	errDBExportSnapshotFailed  = "Unable to export database"
	errDBExportOpenFailed      = "Unable to open database export file"
	errDBExportStatFailed      = "Unable to read database file information"
	errPgDumpUnavailable       = "pg_dump is unavailable; install the PostgreSQL client tools on the server"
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

func newInternalError(msg string, err error) error {
	return &apiError{status: http.StatusInternalServerError, msg: msg, err: err}
}

func abortStatusError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		if apiErr.err != nil {
			logger.ErrorF(c.Request.Context(), "[Status] %s: %v", apiErr.msg, apiErr.err)
		}
		response.AbortWithError(c, apiErr.status, apiErr.msg)
		return
	}
	logger.ErrorF(c.Request.Context(), "[Status] unexpected error: %v", err)
	response.AbortInternal(c, errLogDatabaseStatusFailed)
}
