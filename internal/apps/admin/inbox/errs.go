// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package inbox

import (
	"errors"

	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errInvalidMessageID   = "invalidMessageId"
	errInvalidInboxQuery  = "invalidInboxQuery"
	errInvalidPriority    = "invalidInboxPriority"
	errMessageNotFound    = "inboxMessageNotFound"
	errInboxOpFailed      = "inboxOperationFailed"
	errInboxUnauthorized  = "unauthorized"
)

func abortInboxError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, cpinbox.ErrMessageNotFound):
		response.AbortNotFound(c, errMessageNotFound)
	case errors.Is(err, cpinbox.ErrInvalidFilter):
		response.AbortBadRequest(c, errInvalidPriority)
	case errors.Is(err, cpinbox.ErrInvalidMessage):
		response.AbortBadRequest(c, errInvalidInboxQuery)
	default:
		logger.ErrorF(c.Request.Context(), "[AdminInbox] request failed: %v", err)
		response.AbortInternal(c, errInboxOpFailed)
	}
}
