// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package updater manages GitHub Release checks and in-place application upgrades.
package updater

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errInvalidRepository       = "invalid upstream repository URL"
	errReleaseRequestFailed    = "failed to fetch upstream version"
	errReleaseResponseInvalid  = "invalid upstream version response"
	errNoCompatibleRelease     = "no compatible release was found"
	errNoCompatibleAsset       = "no release asset was found for the current platform"
	errDevelopmentBuild        = "development builds do not support automatic updates"
	errAlreadyUpToDate         = "already running the latest version"
	errUpgradeAlreadyRunning   = "an update is already in progress"
	errAutomaticUpgradeBlocked = "automatic binary replacement is not supported on this platform"
	errUpgradePrepareFailed    = "failed to prepare application update"
	errVersionHistoryLoad      = "failed to load version upgrade history"
	errPendingUpgradeLoad      = "failed to load pending upgrade notices"
	errInvalidUpgradeSelection = "invalid version selection"
	errUpgradeNoticeNotFound   = "upgrade version notice was not found"
	errConfirmUpgradeNotice    = "failed to confirm upgrade notices"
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

func newConflictError(msg string) error {
	return &apiError{status: http.StatusConflict, msg: msg}
}

func newInternalError(msg string, err error) error {
	return &apiError{status: http.StatusInternalServerError, msg: msg, err: err}
}

func abortUpdaterError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		if apiErr.err != nil {
			logger.ErrorF(c.Request.Context(), "[Updater] %s: %v", apiErr.msg, apiErr.err)
		}
		response.AbortWithError(c, apiErr.status, apiErr.msg)
		return
	}
	logger.ErrorF(c.Request.Context(), "[Updater] unexpected error: %v", err)
	response.AbortInternal(c, errUpgradePrepareFailed)
}
