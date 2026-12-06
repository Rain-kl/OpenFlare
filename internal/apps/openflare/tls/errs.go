// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package tls defines shared error messages and HTTP error mapping for certificate management.
package tls

import (
	"errors"
	"net/http"

	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	errTLSCertNotFound              = "TLS certificate not found"
	errTLSOperationFailed           = "Failed to process TLS request"
	errDNSAccountNotFound           = "DNS account not found"
	errDNSAccountOperation          = "DNS account operation failed"
	errCertificateNameRequired      = "certificate name cannot be empty"
	errCertificateNameExists        = "certificate name already exists"
	errCertificateContentRequired   = "certificate content and key content cannot be empty"
	errCertificateContentInvalid    = "certificate or key format is invalid"
	errCertificateDeleteReferenced  = "certificate is still referenced by proxy routes"
	errCertificateOnlyACME          = "only acme certificates can be updated via this endpoint"
	errCertificateOnlyUploadConvert = "only uploaded certificates can be converted to acme"
	errCertificateAlreadyApplying   = "certificate is already applying"
	errCertificateOnlyACMERenew     = "only acme certificates can be renewed"
	errCertificateFilesRequired     = "certificate file and key file cannot be empty"
	errCertificatePEMInvalid        = "invalid certificate PEM content"

	errDNSAccountUsedByDNS = "this DNS account is used by DNS resolution and cannot be deleted"
	errDNSAccountInUse     = "this DNS account is used by certificates and cannot be deleted"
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
	return abortTLSError(c, err, errTLSCertNotFound, errTLSOperationFailed)
}

func handleDNSAccountError(c *gin.Context, err error) bool {
	var invalid dnsaccount.InvalidInput
	if errors.As(err, &invalid) {
		response.AbortBadRequest(c, invalid.Error())
		return true
	}
	return abortTLSError(c, err, errDNSAccountNotFound, errDNSAccountOperation)
}

func abortTLSError(c *gin.Context, err error, notFoundMsg, fallbackMsg string) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.AbortNotFound(c, notFoundMsg)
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
			logger.ErrorF(c.Request.Context(), "[TLS] operation failed: %v", err)
			response.AbortInternal(c, fallbackMsg)
		}
		return true
	}
	logger.ErrorF(c.Request.Context(), "[TLS] operation failed: %v", err)
	response.AbortInternal(c, fallbackMsg)
	return true
}
