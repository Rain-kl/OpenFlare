// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// ListRelaysHandler lists all tunnel relay PoPs.
// @Summary 获取中继 PoP 列表
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]tunnel.RelayView} "中继节点列表"
// @Failure 401 {object} response.Any "未登录"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays [get]
func ListRelaysHandler(c *gin.Context) {
	relays, err := ListRelays(c.Request.Context())
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(relays))
}

// GetTunnelReleaseHandler returns the latest tunnel-v* release metadata.
// @Summary 获取隧道组件最新版本信息
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param channel query string false "发布渠道（stable/preview）"
// @Success 200 {object} response.Any{data=tunnel.TunnelReleaseInfo} "版本信息"
// @Failure 400 {object} response.Any "参数或查询错误"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/release [get]
func GetTunnelReleaseHandler(c *gin.Context) {
	info, err := GetLatestTunnelRelease(c.Request.Context(), c.Query("channel"))
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(info))
}
