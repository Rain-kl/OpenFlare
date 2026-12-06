// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package zone

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Validation and conflict errors returned when registering roots and hostnames.
var (
	ErrInvalidZoneRoot     = errors.New(errZoneRootInvalid)
	ErrDomainOutsideZone   = errors.New(errDomainOutsideZone)
	ErrDomainExists        = errors.New(errDomainExists)
	ErrCertificateNotFound = errors.New(errCertificateNotFound)

	errDomainBound          = errors.New(errDomainBoundToRoute)
	errZoneHasDomainsErr    = errors.New(errZoneHasDomains)
	errStatsRangeInvalidErr = errors.New(errStatsRangeInvalid)
)

const (
	errZoneRootInvalid     = "zone must be a valid registered root domain"
	errDomainOutsideZone   = "domain does not belong to this zone"
	errZoneNotFound        = "Zone was not found"
	errDomainNotFound      = "Domain was not found"
	errDomainExists        = "domain already exists"
	errCertificateNotFound = "selected certificate was not found"
	errDomainBoundToRoute  = "domain is bound to a proxy route; remove the binding first"
	errZoneHasDomains      = "root domain still contains domains; delete them all first"
	errStatsRangeInvalid   = "invalid time range; select 24h, 7d or 30d"
	errZoneOperationFailed = "Failed to process zone request"
)

type apiError struct {
	status int
	err    error
}

func (e *apiError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *apiError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// StatusCode returns the HTTP status code associated with this error.
func (e *apiError) StatusCode() int { return e.status }

func badRequestErr(err error) error {
	if err == nil {
		return nil
	}
	return &apiError{status: http.StatusBadRequest, err: err}
}

func notFoundErr(err error) error {
	if err == nil {
		return nil
	}
	return &apiError{status: http.StatusNotFound, err: err}
}

func conflictErr(err error) error {
	if err == nil {
		return nil
	}
	return &apiError{status: http.StatusConflict, err: err}
}

func abort(c *gin.Context, err error, missing string) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.AbortNotFound(c, missing)
		return true
	}
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch apiErr.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, apiErr.Error())
		case http.StatusNotFound:
			response.AbortNotFound(c, apiErr.Error())
		case http.StatusConflict:
			response.AbortConflict(c, apiErr.Error())
		default:
			logger.ErrorF(c.Request.Context(), "[Zone] operation failed: %v", err)
			response.AbortInternal(c, errZoneOperationFailed)
		}
		return true
	}
	logger.ErrorF(c.Request.Context(), "[Zone] operation failed: %v", err)
	response.AbortInternal(c, errZoneOperationFailed)
	return true
}
