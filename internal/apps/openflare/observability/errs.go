// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package observability defines shared error messages for observability operations.
package observability

const (
	errReplayUnavailable      = "intelligence replay requires an enabled, idle engine and an active log store"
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
