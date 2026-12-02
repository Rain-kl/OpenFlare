// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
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

// GetRelayHandler gets one tunnel relay PoP by ID.
// @Summary 获取中继 PoP 详情
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Success 200 {object} response.Any{data=tunnel.RelayView} "中继详情"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id} [get]
func GetRelayHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := GetRelay(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// GetRelayDeployHandler gets deployment command for an existing relay PoP.
// @Summary 获取中继 PoP 部署命令
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Success 200 {object} response.Any{data=tunnel.RelayDeployView} "部署命令与凭证"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/deploy [get]
func GetRelayDeployHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := GetRelayDeploy(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// CreateRelayHandler creates a new tunnel relay PoP.
// @Summary 创建中继 PoP
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param body body tunnel.RelayInput true "中继节点参数"
// @Success 200 {object} response.Any{data=tunnel.RelayDeployView} "创建成功及部署命令"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays [post]
func CreateRelayHandler(c *gin.Context) {
	var input RelayInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := CreateRelay(c.Request.Context(), input)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UpdateRelayHandler updates a tunnel relay PoP.
// @Summary 更新中继 PoP
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Param body body tunnel.RelayInput true "中继节点参数"
// @Success 200 {object} response.Any{data=tunnel.RelayView} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/update [post]
func UpdateRelayHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input RelayInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := UpdateRelay(c.Request.Context(), id, input)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// DeleteRelayHandler deletes a tunnel relay PoP.
// @Summary 删除中继 PoP
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Success 200 {object} response.Any{data=string} "删除成功"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/delete [post]
func DeleteRelayHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	if err := DeleteRelay(c.Request.Context(), id); handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// RotateRelayTokenHandler rotates a relay PoP access token.
// @Summary 轮换中继访问令牌
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Success 200 {object} response.Any{data=tunnel.RelayDeployView} "轮换后的凭证"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/rotate-token [post]
func RotateRelayTokenHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := RotateRelayToken(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// SetRelayDrainingHandler sets draining mode on a relay PoP.
// @Summary 设置中继排空状态
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Param body body tunnel.RelayDrainInput true "排空开关"
// @Success 200 {object} response.Any{data=tunnel.RelayView} "更新后的中继"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/drain [post]
func SetRelayDrainingHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input RelayDrainInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := SetRelayDraining(c.Request.Context(), id, input.Draining)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// QuarantineRelayHandler quarantines a relay PoP.
// @Summary 紧急隔离中继 PoP
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Param body body tunnel.RelayQuarantineInput false "隔离原因"
// @Success 200 {object} response.Any{data=tunnel.RelayView} "已隔离的中继"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/quarantine [post]
func QuarantineRelayHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input RelayQuarantineInput
	if c.Request.ContentLength > 0 {
		if err := bindOptionalJSONBody(c.Request.Body, &input); err != nil {
			response.AbortBadRequest(c, "invalid parameters")
			return
		}
	}
	view, err := QuarantineRelay(c.Request.Context(), id, input.Reason)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UnquarantineRelayHandler unquarantines a relay PoP and issues a fresh access token.
// @Summary 解除中继隔离并签发新令牌
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Success 200 {object} response.Any{data=tunnel.RelayDeployView} "解除隔离后的中继"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/unquarantine [post]
func UnquarantineRelayHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := UnquarantineRelay(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// RequestRelayBinaryUpdateHandler schedules a self-update on a relay PoP.
// @Summary 下发中继二进制更新
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继节点 ID"
// @Param body body tunnel.BinaryUpdateInput false "更新参数"
// @Success 200 {object} response.Any{data=tunnel.RelayView} "更新已登记"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "中继不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/{id}/update-binary [post]
func RequestRelayBinaryUpdateHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input BinaryUpdateInput
	if c.Request.ContentLength > 0 {
		if err := bindOptionalJSONBody(c.Request.Body, &input); err != nil {
			response.AbortBadRequest(c, "invalid parameters")
			return
		}
	}
	view, err := RequestRelayBinaryUpdate(c.Request.Context(), id, input)
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// GetRelayBootstrapTokenHandler gets the global relay discovery bootstrap token.
// @Summary 获取中继发现引导令牌
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=tunnel.RelayBootstrapView} "中继引导令牌"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/bootstrap-token [get]
func GetRelayBootstrapTokenHandler(c *gin.Context) {
	view, err := GetRelayBootstrapToken(c.Request.Context())
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// RotateRelayBootstrapTokenHandler rotates the global relay discovery bootstrap token.
// @Summary 轮换中继发现引导令牌
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=tunnel.RelayBootstrapView} "新中继引导令牌"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-relays/bootstrap-token/rotate [post]
func RotateRelayBootstrapTokenHandler(c *gin.Context) {
	view, err := RotateRelayBootstrapToken(c.Request.Context())
	if handleTunnelLogicError(c, err, errRelayNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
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
