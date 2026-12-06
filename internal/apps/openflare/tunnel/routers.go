// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func handleTunnelLogicError(c *gin.Context, err error, notFoundMsg string) bool {
	if err == nil {
		return false
	}
	var qe *quarantineError
	if errors.As(err, &qe) {
		c.Header(quarantinedHeader, quarantinedHeaderTrue)
		response.AbortForbidden(c, qe.Error())
		return true
	}
	var le *logicError
	if errors.As(err, &le) {
		switch le.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, le.msg)
		case http.StatusNotFound:
			response.AbortNotFound(c, le.msg)
		case http.StatusConflict:
			response.AbortConflict(c, le.msg)
		default:
			response.AbortInternal(c, errTunnelOperationFailed)
		}
		return true
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.AbortNotFound(c, notFoundMsg)
		return true
	}
	logger.ErrorF(c.Request.Context(), "[Tunnel] API failed: %v", err)
	response.AbortInternal(c, errTunnelOperationFailed)
	return true
}

func bindOptionalJSONBody(body io.Reader, target any) error {
	if err := json.NewDecoder(body).Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
