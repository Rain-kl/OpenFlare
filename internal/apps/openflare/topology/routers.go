// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package topology

import (
	"net/http"

	"github.com/Rain-kl/Wavelet/internal/shared/response"
	"github.com/Rain-kl/Wavelet/pkg/logger"
	"github.com/gin-gonic/gin"
)

// ReadHandler returns a current inventory and observed connection snapshot.
// @Summary 查看节点网络拓扑
// @Tags openflare-network-tools
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=topology.Snapshot}
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/network-tools/topology [get]
func ReadHandler(c *gin.Context) {
	snapshot, err := read(c.Request.Context())
	if err != nil {
		logger.ErrorF(c.Request.Context(), "load network topology: %v", err)
		response.AbortInternal(c, "networkTopologyUnavailable")
		return
	}
	c.JSON(http.StatusOK, response.OK(snapshot))
}
