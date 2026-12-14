// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package observability defines shared error messages for observability operations.
package observability

const (
	errReplayUnavailable      = "intelligence replay requires an enabled, idle or paused engine without an active worker lease"
	errPauseUnavailable       = "intelligence pause requires an enabled engine"
	errStartUnavailable       = "intelligence start requires an enabled engine without an active log database migration"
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
