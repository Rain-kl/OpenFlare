// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package apply_log manages the application of configuration change logs,
// including validation and retention policy enforcement.
package apply_log

const (
	errRetentionDaysOutOfRange = "retention_days must be between 1 and 3650"
	errApplyLogOperation       = "apply log operation failed"
)

// validationError marks client-correctable input problems.
type validationError struct {
	msg string
}

func (e *validationError) Error() string { return e.msg }

func newValidationError(msg string) error {
	return &validationError{msg: msg}
}
