// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// RelayRegisterHandler handles bootstrap or credentialed registration for openflare-relay.
// @Summary 注册隧道中继 PoP
// @Tags openflare-relay
// @Accept json
// @Produce json
// @Param X-Relay-Token header string false "中继令牌或发现引导令牌"
// @Param body body protocol.RelayRegisterRequest true "中继注册信息"
// @Success 200 {object} response.Any{data=protocol.RelayRegisterResponse} "注册响应"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "中继已隔离"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/relay/register [post]
func RelayRegisterHandler(c *gin.Context) {
	var req protocol.RelayRegisterRequest
	if !httpx.BindJSON(c, &req) {
		return
	}
	authRelay, _ := RelayFromContext(c)
	resp, err := RegisterRelay(c.Request.Context(), authRelay, req, clientIPFromRequest(c))
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// RelayHeartbeatHandler records relay PoP metrics and verifies active Rathole connector leases.
// @Summary 中继 PoP 心跳与租约续期
// @Tags openflare-relay
// @Accept json
// @Produce json
// @Param X-Relay-Token header string true "中继访问令牌"
// @Param body body protocol.RelayHeartbeatPayload true "中继心跳载荷"
// @Success 200 {object} response.Any{data=protocol.RelayHeartbeatResponse} "心跳响应"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "中继已隔离"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/relay/heartbeat [post]
func RelayHeartbeatHandler(c *gin.Context) {
	var payload protocol.RelayHeartbeatPayload
	if !httpx.BindJSON(c, &payload) {
		return
	}
	relay, ok := RelayFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errRelayTokenInvalid)
		return
	}
	resp, err := HeartbeatRelay(c.Request.Context(), relay, payload, clientIPFromRequest(c))
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// RelayConfigHandler returns active authorized Rathole services and gateway config for openflare-relay.
// @Summary 拉取中继运行时配置
// @Tags openflare-relay
// @Produce json
// @Param X-Relay-Token header string true "中继访问令牌"
// @Param capability query string false "计算转发能力标识 compute-ingress-v1"
// @Success 200 {object} response.Any{data=protocol.RelayRuntimeConfigResponse} "中继运行时配置"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "中继已隔离"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/relay/config [get]
func RelayConfigHandler(c *gin.Context) {
	relay, ok := RelayFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errRelayTokenInvalid)
		return
	}
	resp, err := GetRelayRuntimeConfig(c.Request.Context(), relay, c.Query("capability") == protocol.ComputeIngressCapability)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// RelayWebSocketHandler upgrades a control-plane wake WebSocket for openflare-relay.
// @Summary 中继控制面 WebSocket
// @Tags openflare-relay
// @Param X-Relay-Token header string true "中继访问令牌"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/relay/ws [get]
func RelayWebSocketHandler(c *gin.Context) {
	relay, ok := RelayFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errRelayTokenInvalid)
		return
	}
	websocket.ServeRelay(c, relay.RelayID)
}

// TunnelHeartbeatHandler records an openflared connector heartbeat.
// @Summary 连接器心跳上报
// @Tags openflare-tunnel-agent
// @Accept json
// @Produce json
// @Param X-Tunnel-Token header string true "隧道访问令牌"
// @Param body body protocol.TunnelConnectorHeartbeatPayload true "连接器心跳载荷"
// @Success 200 {object} response.Any{data=protocol.TunnelConnectorHeartbeatResponse} "心跳响应"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "隧道已隔离或连接器已吊销"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/tunnel/heartbeat [post]
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
func TunnelHeartbeatHandler(c *gin.Context) {
	var payload protocol.TunnelConnectorHeartbeatPayload
	if !httpx.BindJSON(c, &payload) {
		return
	}
	tun, ok := TunnelFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errTunnelTokenInvalid)
		return
	}
	resp, err := HeartbeatConnector(c.Request.Context(), tun, payload, clientIPFromRequest(c))
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// TunnelConfigHandler returns candidate relays, active grants, CIDR rules, and routes for openflared.
// @Summary 拉取连接器配置与候选中继目录
// @Tags openflare-tunnel-agent
// @Produce json
// @Param X-Tunnel-Token header string true "隧道访问令牌"
// @Param connector_id query string false "连接器实例 ID"
// @Param edge_ingress query bool false "支持 Edge 单端口接入"
// @Success 200 {object} response.Any{data=protocol.TunnelConnectorConfigResponse} "连接器配置"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "隧道已隔离"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/tunnel/config [get]
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
func TunnelConfigHandler(c *gin.Context) {
	tun, ok := TunnelFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errTunnelTokenInvalid)
		return
	}
	resp, err := GetConnectorConfig(c.Request.Context(), tun, connectorIDFromRequest(c), c.Query("edge_ingress") == "true")
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// TunnelNegotiateAttachmentsHandler issues per-relay Rathole session grants for closest-K relays.
// @Summary 协商连接器中继挂载租约
// @Tags openflare-tunnel-agent
// @Accept json
// @Produce json
// @Param X-Tunnel-Token header string true "隧道访问令牌"
// @Param body body protocol.TunnelNegotiateAttachmentsRequest true "选定中继请求"
// @Success 200 {object} response.Any{data=protocol.TunnelNegotiateAttachmentsResponse} "签发会话凭证"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "隧道已隔离"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/tunnel/attachments [post]
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
func TunnelNegotiateAttachmentsHandler(c *gin.Context) {
	var req protocol.TunnelNegotiateAttachmentsRequest
	if !httpx.BindJSON(c, &req) {
		return
	}
	tun, ok := TunnelFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errTunnelTokenInvalid)
		return
	}
	resp, err := NegotiateConnectorAttachments(c.Request.Context(), tun, req, clientIPFromRequest(c))
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// TunnelWebSocketHandler upgrades a control-plane wake WebSocket for an openflared connector.
// @Summary 连接器控制面 WebSocket
// @Tags openflare-tunnel-agent
// @Param X-Tunnel-Token header string true "隧道访问令牌"
// @Param X-Connector-ID header string false "连接器实例 ID"
// @Param connector_id query string false "连接器实例 ID"
// @Failure 400 {object} response.Any "缺少连接器 ID"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "隧道已隔离或连接器已吊销"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/tunnel/ws [get]
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
func TunnelWebSocketHandler(c *gin.Context) {
	tun, ok := TunnelFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errTunnelTokenInvalid)
		return
	}
	connectorID := connectorIDFromRequest(c)
	if connectorID == "" {
		response.AbortBadRequest(c, errTunnelConnectorRequired)
		return
	}
	websocket.ServeConnector(c, tun.ID, connectorID)
}
