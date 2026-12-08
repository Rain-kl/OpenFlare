// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package option provides option management validation and HTTP error handling.
package option

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errInvalidParams       = "invalid parameters"
	errGeoIPProvider       = "geolocation provider must be disabled, mmdb, ip-api, geojs, ipinfo, internetdata or ip2location"
	errGeoIPIPEmpty        = "IP address must not be empty"
	errGeoIPIPInvalid      = "invalid IP address format"
	errOptionOperationFail = "Failed to process option request"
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

func handleLogicError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch apiErr.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, apiErr.Error())
		default:
			logger.ErrorF(c.Request.Context(), "[Option] operation failed: %v", err)
			response.AbortInternal(c, errOptionOperationFail)
		}
		return true
	}
	logger.ErrorF(c.Request.Context(), "[Option] operation failed: %v", err)
	response.AbortInternal(c, errOptionOperationFail)
	return true
}
