// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// ListTunnelsHandler lists all logical tunnels.
// @Summary 获取隧道列表
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]tunnel.TunnelView} "隧道列表"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels [get]
func ListTunnelsHandler(c *gin.Context) {
	views, err := ListTunnels(c.Request.Context())
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(views))
}

// GetTopologyHandler returns global tunnel mesh topology.
// @Summary 获取隧道全局拓扑视图
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=tunnel.TunnelTopologyView} "拓扑数据"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/topology [get]
func GetTopologyHandler(c *gin.Context) {
	topology, err := GetTopology(c.Request.Context())
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(topology))
}

// GetTunnelHandler returns full details for a single logical tunnel.
// @Summary 获取隧道详情
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Success 200 {object} response.Any{data=tunnel.TunnelDetailView} "隧道详情"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id} [get]
func GetTunnelHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	detail, err := GetTunnelDetail(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(detail))
}

// GetTunnelDeployHandler returns deployment command and credentials for a logical tunnel.
// @Summary 获取隧道连接器部署命令
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Success 200 {object} response.Any{data=tunnel.TunnelDeployView} "部署命令与凭证"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/deploy [get]
func GetTunnelDeployHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := GetTunnelDeploy(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// CreateTunnelHandler creates a logical tunnel.
// @Summary 创建隧道
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param body body tunnel.TunnelInput true "隧道参数"
// @Success 200 {object} response.Any{data=tunnel.TunnelDeployView} "创建成功及部署命令"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 409 {object} response.Any "计算节点已绑定隧道"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels [post]
func CreateTunnelHandler(c *gin.Context) {
	var input TunnelInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	if user, ok := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey); ok {
		input.ownerID = user.ID
	}
	view, err := CreateTunnel(c.Request.Context(), input)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UpdateTunnelHandler updates a logical tunnel.
// @Summary 更新隧道配置
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Param body body tunnel.TunnelInput true "隧道参数"
// @Success 200 {object} response.Any{data=tunnel.TunnelView} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 409 {object} response.Any "计算节点绑定不可变更"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/update [post]
func UpdateTunnelHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input TunnelInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	if user, ok := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey); ok {
		input.ownerID = user.ID
	}
	view, err := UpdateTunnel(c.Request.Context(), id, input)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// DeleteTunnelHandler deletes a logical tunnel.
// @Summary 删除隧道
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Success 200 {object} response.Any{data=string} "删除成功"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 409 {object} response.Any "隧道仍被路由引用"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/delete [post]
func DeleteTunnelHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	if err := DeleteTunnel(c.Request.Context(), id); handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// RotateTunnelTokenHandler rotates a logical tunnel access token.
// @Summary 轮换隧道接入令牌
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Success 200 {object} response.Any{data=tunnel.TunnelDeployView} "新凭证与部署命令"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/rotate-token [post]
func RotateTunnelTokenHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := RotateTunnelToken(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// QuarantineTunnelHandler isolates a logical tunnel.
// @Summary 紧急隔离隧道
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Param body body tunnel.TunnelQuarantineInput false "隔离原因"
// @Success 200 {object} response.Any{data=tunnel.TunnelView} "已隔离的隧道"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/quarantine [post]
func QuarantineTunnelHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input TunnelQuarantineInput
	if c.Request.ContentLength > 0 {
		if err := bindOptionalJSONBody(c.Request.Body, &input); err != nil {
			response.AbortBadRequest(c, "invalid parameters")
			return
		}
	}
	view, err := QuarantineTunnel(c.Request.Context(), id, input.Reason)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UnquarantineTunnelHandler clears tunnel quarantine and issues a fresh token.
// @Summary 解除隧道隔离并签发新令牌
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Success 200 {object} response.Any{data=tunnel.TunnelDeployView} "解除隔离后的隧道"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/unquarantine [post]
func UnquarantineTunnelHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := UnquarantineTunnel(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// RequestTunnelBinaryUpdateHandler requests self-update across connectors of a tunnel.
// @Summary 下发连接器二进制更新
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Param body body tunnel.BinaryUpdateInput false "更新参数"
// @Success 200 {object} response.Any{data=tunnel.TunnelView} "更新已登记"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/update-binary [post]
func RequestTunnelBinaryUpdateHandler(c *gin.Context) {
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
	view, err := RequestTunnelBinaryUpdate(c.Request.Context(), id, input)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// RevokeConnectorHandler revokes a single openflared replica belonging to a tunnel.
// @Summary 吊销指定连接器副本
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Param connector_id path string true "连接器实例 ID"
// @Success 200 {object} response.Any{data=string} "吊销成功"
// @Failure 404 {object} response.Any "隧道或连接器不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/connectors/{connector_id}/revoke [post]
func RevokeConnectorHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	connectorID := strings.TrimSpace(c.Param("connector_id"))
	if err := RevokeConnector(c.Request.Context(), id, connectorID); handleTunnelLogicError(c, err, errTunnelConnectorNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// CreateTunnelServiceHandler creates an L4 TCP/UDP exposed service under a tunnel.
// @Summary 创建隧道 L4 端口转发服务
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Param body body tunnel.TunnelServiceInput true "L4 服务参数"
// @Success 200 {object} response.Any{data=tunnel.TunnelServiceView} "创建成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "隧道不存在"
// @Failure 409 {object} response.Any "端口冲突"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/services [post]
func CreateTunnelServiceHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input TunnelServiceInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := CreateTunnelService(c.Request.Context(), id, input)
	if handleTunnelLogicError(c, err, errTunnelNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UpdateTunnelServiceHandler updates an L4 TCP/UDP exposed service under a tunnel.
// @Summary 更新隧道 L4 端口转发服务
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Param service_id path int true "服务 ID"
// @Param body body tunnel.TunnelServiceInput true "L4 服务参数"
// @Success 200 {object} response.Any{data=tunnel.TunnelServiceView} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "服务不存在"
// @Failure 409 {object} response.Any "端口冲突"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/services/{service_id}/update [post]
func UpdateTunnelServiceHandler(c *gin.Context) {
	tunnelID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	serviceID, ok := httpx.NamedIDParam(c, "service_id")
	if !ok {
		return
	}
	var input TunnelServiceInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := UpdateTunnelService(c.Request.Context(), tunnelID, serviceID, input)
	if handleTunnelLogicError(c, err, errTunnelServiceNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// DeleteTunnelServiceHandler deletes an L4 TCP/UDP exposed service under a tunnel.
// @Summary 删除隧道 L4 端口转发服务
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "隧道 ID"
// @Param service_id path int true "服务 ID"
// @Success 200 {object} response.Any{data=string} "删除成功"
// @Failure 404 {object} response.Any "服务不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnels/{id}/services/{service_id}/delete [post]
func DeleteTunnelServiceHandler(c *gin.Context) {
	tunnelID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	serviceID, ok := httpx.NamedIDParam(c, "service_id")
	if !ok {
		return
	}
	if err := DeleteTunnelService(c.Request.Context(), tunnelID, serviceID); handleTunnelLogicError(c, err, errTunnelServiceNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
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
