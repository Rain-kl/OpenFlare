// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package auth_source 提供认证源管理功能
package auth_source

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const (
	errAuthSourceInvalidParams       = "invalid request parameters"
	errAuthSourceNotFound            = "authentication source not found"
	errAuthSourceAlreadyExists       = "authentication source name already exists"
	errAuthSourceListFailed          = "failed to list authentication sources"
	errAuthSourceCreateFailed        = "failed to create authentication source"
	errAuthSourceUpdateFailed        = "failed to update authentication source"
	errAuthSourceToggleFailed        = "failed to toggle authentication source"
	errAuthSourceDeleteFailed        = "failed to delete authentication source"
	errAuthSourceDiscoveryURLMissing = "OIDC authentication sources require a Discovery URL"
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

func abortAuthSourceError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		response.AbortWithError(c, apiErr.status, apiErr.message)
		return
	}
	response.AbortInternal(c, errAuthSourceListFailed)
}
