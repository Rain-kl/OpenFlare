// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package task

// RetryError identifies a rejected retry without depending on the message language.
type RetryError struct {
	Err      error
	NotFound bool
}

func (e *RetryError) Error() string { return e.Err.Error() }
func (e *RetryError) Unwrap() error { return e.Err }

const (
	errUnknownTaskType            = "unknown task type: %s"
	errAsynqClientNotInitialized  = "asynq client is not initialized"
	errCreateTaskExecutionFailed  = "failed to create task execution record: %w"
	errTaskEnqueueFailed          = "failed to enqueue task: %w"
	errTaskExecutionNotFound      = "task execution was not found: %w"
	errRetryOnlyFailedTask        = "only failed tasks can be retried; current status: %s"
	errTaskNotRetryable           = "this task cannot be retried"
	errCreateRetryExecutionFailed = "failed to create retry execution record: %w"
	errRetryTaskEnqueueFailed     = "failed to enqueue retry task: %w"
	errUnregisteredTaskHandler    = "unregistered task handler: %s"
)
