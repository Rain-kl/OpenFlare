// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package exec

import "errors"

// ErrWebShellDisabled is returned when startup configuration disables command dispatch.
var ErrWebShellDisabled = errors.New(errExecDisabled)

// ErrTaskNotFound is returned when a remote execution task or target result does not exist in history.
var ErrTaskNotFound = errors.New(errExecTaskNotFound)

// ErrStorageUnavailable is returned when Redis-backed remote execution history storage is not initialized.
var ErrStorageUnavailable = errors.New(errExecStorageUnavailable)

// validationError marks client-correctable input problems.
type validationError struct {
	msg string
}

func (e *validationError) Error() string { return e.msg }

// IsValidationError reports whether the command was rejected before dispatch.
func IsValidationError(err error) bool {
	var validation *validationError
	return errors.As(err, &validation)
}

func newValidationError(msg string) error {
	return &validationError{msg: msg}
}

const (
	errExecDisabled         = "remote execution is disabled on this server"
	errExecCommandRequired  = "command must not be empty"
	errExecCommandTooLong   = "command exceeds maximum allowed length"
	errExecClientsRequired  = "at least one target node must be selected"
	errExecNoValidClients   = "none of the specified target nodes exist"
	errExecTaskIDRequired   = "task_id must not be empty"
	errExecTaskNotFound     = "remote execution task was not found"
	errExecResultInvalid    = "invalid remote execution result payload"
	errExecNodeQuarantined  = "node is quarantined"
	errExecNodeOffline      = "node is offline"
	errExecNodeDisconnected = "node is not connected via WebSocket"
	errExecOperationFailed  = "remote execution operation failed"
	errExecStorageUnavailable = "remote execution history storage requires Redis"
)
