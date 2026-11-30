// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package observability defines shared error messages for observability operations.
package observability

const (
	errInvalidStatusCode      = "status_code must be an integer between 100 and 599"
	errObservabilityOperation = "observability operation failed"
)

// validationError marks client-correctable query problems.
type validationError struct {
	msg string
}

func (e *validationError) Error() string { return e.msg }

func newValidationError(msg string) error {
	return &validationError{msg: msg}
}
