// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package origin defines shared error messages and HTTP error mapping for origin management.
package origin

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	errOriginAddressRequired  = "origin address must not be empty"
	errOriginAddressInvalid   = "invalid origin address format"
	errOriginAddressExists    = "origin address already exists"
	errOriginDeleteReferenced = "this origin is still referenced by rules and cannot be deleted"
	errOriginMissingPort      = "origin address is missing a port"
	errOriginNotFound         = "Origin was not found"
	errOriginOperationFailed  = "Failed to process origin request"
)

type apiError struct {
	status int
	msg    string
	err    error
}

func (e *apiError) Error() string {
	if e == nil {
		return ""
	}
	if e.msg != "" {
		return e.msg
	}
	if e.err != nil {
		return e.err.Error()
	}
	return ""
}

func (e *apiError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// StatusCode returns the HTTP status code associated with this error.
func (e *apiError) StatusCode() int { return e.status }

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, msg: msg}
}

func badRequestWrap(err error) error {
	if err == nil {
		return nil
	}
	return &apiError{status: http.StatusBadRequest, err: err}
}

func conflictError(msg string) error {
	return &apiError{status: http.StatusConflict, msg: msg}
}

func handleLogicError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.AbortNotFound(c, errOriginNotFound)
		return true
	}
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch apiErr.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, apiErr.Error())
		case http.StatusConflict:
			response.AbortConflict(c, apiErr.Error())
		default:
			logger.ErrorF(c.Request.Context(), "[Origin] operation failed: %v", err)
			response.AbortInternal(c, errOriginOperationFailed)
		}
		return true
	}
	logger.ErrorF(c.Request.Context(), "[Origin] operation failed: %v", err)
	response.AbortInternal(c, errOriginOperationFailed)
	return true
}
