// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	errInvalidEventID        = "invalid event id"
	errInvalidChannelID      = "invalid channel id"
	errEventNotFound         = "notification event not found"
	errChannelNotFound       = "channel not found"
	errListEventsFailed      = "failed to list notification events"
	errLoadPushEventFailed   = "failed to load notification event"
	errCreateEventFailed     = "failed to create notification event"
	errUpdateEventFailed     = "failed to update notification event"
	errDeleteEventFailed     = "failed to delete notification event"
	errToggleEventFailed     = "failed to update notification event status"
	errListHistoriesFailed   = "failed to list notification histories"
	errListChannelsFailed    = "failed to list push channels"
	errCreateChannelFailed   = "failed to create push channel"
	errUpdateChannelFailed   = "failed to update push channel"
	errDeleteChannelFailed   = "failed to delete push channel"
	errEnqueuePushFailed     = "failed to enqueue notification task"
	errTestPushFailed        = "failed to send test notification"
	errDuplicateEvent        = "this notification event is already configured"
	errInvalidEventTemplate  = "custom template is not a valid JSON format"
	errEnableWithoutChannels = "cannot enable event without any push channels configured"
	errDuplicateChannel      = "channel name already exists"
	errUnsupportedTaskType   = "unsupported task type"
	errMissingEventTarget    = "either event_key or task_type must be provided"
	errUnsupportedEventKey   = "unsupported built-in event key"
)

type apiError struct {
	status int
	msg    string
	err    error
}

func (e *apiError) Error() string {
	return e.msg
}

func (e *apiError) Unwrap() error {
	return e.err
}

func newBadRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, msg: msg}
}

func newNotFoundError(msg string) error {
	return &apiError{status: http.StatusNotFound, msg: msg}
}

func newInternalError(msg string, err error) error {
	return &apiError{status: http.StatusInternalServerError, msg: msg, err: err}
}

func mapNotFoundOrInternal(err error, notFoundMsg, internalMsg string) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return newNotFoundError(notFoundMsg)
	}
	return newInternalError(internalMsg, err)
}

func abortPushError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		if apiErr.status >= http.StatusInternalServerError && apiErr.err != nil {
			logger.ErrorF(c.Request.Context(), "[Push] %s: %v", apiErr.msg, apiErr.err)
		}
		response.AbortWithError(c, apiErr.status, apiErr.msg)
		return
	}
	logger.ErrorF(c.Request.Context(), "[Push] unexpected error: %v", err)
	response.AbortInternal(c, errListEventsFailed)
}
