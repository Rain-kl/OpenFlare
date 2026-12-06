// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package ping

import "errors"

const (
	errPingTaskNotFound        = "ping task was not found"
	errPingTaskIDInvalid       = "ping task ID must be nonzero"
	errPingTaskNameRequired    = "ping task name must not be empty"
	errPingTaskNameTooLong     = "ping task name must not exceed 255 characters"
	errPingTaskTypeInvalid     = "ping task type must be icmp, tcp, or http"
	errPingTaskTargetRequired  = "ping task target must not be empty"
	errPingTaskTargetTooLong   = "ping task target must not exceed 255 characters"
	errPingTaskIntervalInvalid = "ping task interval must be between 10 and 86400 seconds"
	errPingTaskIDsRequired     = "at least one ping task id is required"
	errPingTaskBatchRequired   = "at least one ping task update is required"
	errPingTaskWeightsRequired = "at least one ping task weight is required"
	errPingTaskWeightIDInvalid = "invalid ping task id in order map"
	errPingResultInvalid       = "invalid ping result payload"
	errNodeNotFound            = "node was not found"
	errPingOperationFailed     = "ping operation failed"
)

type validationError struct {
	msg string
}

func (e *validationError) Error() string { return e.msg }

func newValidationError(msg string) error {
	return &validationError{msg: msg}
}

// IsValidationError reports whether err is a client-correctable payload error.
// Callers outside the package use it to choose 400 instead of a sanitized 500.
func IsValidationError(err error) bool {
	var ve *validationError
	return errors.As(err, &ve)
}
