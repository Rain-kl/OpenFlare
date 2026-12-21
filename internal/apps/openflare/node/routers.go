// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func handleLogicError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	var tagErr *tagLogicError
	if errors.As(err, &tagErr) {
		abortTagLogicError(c, err, errNodeOperationFailed)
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
			response.AbortInternal(c, errNodeOperationFailed)
		}
		return true
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.AbortNotFound(c, errNodeNotFound)
		return true
	}
	logger.ErrorF(c.Request.Context(), "[Node] API failed: %v", err)
	response.AbortInternal(c, errNodeOperationFailed)
	return true
}

// ListNodesHandler lists all nodes.
// @Summary 获取节点列表
// @Description 返回所有节点及最新配置下发记录，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]node.View} "节点列表"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes [get]
func ListNodesHandler(c *gin.Context) {
	nodes, err := ListNodes(c.Request.Context())
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(nodes))
}

// CreateNodeHandler creates a node.
// @Summary 创建节点
// @Description 创建新的边缘节点记录，需要管理员权限
// @Tags openflare-node
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param body body node.Input true "节点参数"
// @Success 200 {object} response.Any{data=node.View} "创建成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes [post]
func CreateNodeHandler(c *gin.Context) {
	var input Input
	if !httpx.BindJSON(c, &input) {
		return
	}
	if user, ok := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey); ok {
		input.OwnerUserID = user.ID
	}
	view, err := CreateNode(c.Request.Context(), input)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UpdateNodeHandler updates a node.
// @Summary 更新节点
// @Description 更新指定节点的配置信息，需要管理员权限
// @Tags openflare-node
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Param body body node.Input true "节点参数"
// @Success 200 {object} response.Any{data=node.View} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/update [post]
func UpdateNodeHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input Input
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := UpdateNode(c.Request.Context(), id, input)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

type tunnelIngressInput struct {
	Port *uint16 `json:"port" binding:"required"`
}

// SetTunnelIngressPortHandler changes the Edge's single Tunnel ingress port.
// @Summary 配置 Edge 内网穿透接入端口
// @Tags openflare-node
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Param body body tunnelIngressInput true "TCP 接入端口，0 表示停用"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/nodes/{id}/tunnel-ingress [put]
func SetTunnelIngressPortHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input tunnelIngressInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	user, ok := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if !ok || user == nil {
		response.AbortNotFound(c, errNodeNotFound)
		return
	}
	if handleLogicError(c, SetTunnelIngressPort(c.Request.Context(), user.ID, id, *input.Port)) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// DeleteNodeHandler deletes a node.
// @Summary 删除节点
// @Description 删除指定节点记录，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Success 200 {object} response.Any{data=string} "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/delete [post]
func DeleteNodeHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	if err := DeleteNode(c.Request.Context(), id); handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// GetBootstrapTokenHandler returns the global discovery token.
// @Summary 获取引导令牌
// @Description 返回全局节点发现引导令牌，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=node.BootstrapView} "引导令牌"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/bootstrap-token [get]
func GetBootstrapTokenHandler(c *gin.Context) {
	view, err := GetBootstrapToken(c.Request.Context())
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// RotateBootstrapTokenHandler rotates the global discovery token.
// @Summary 轮换引导令牌
// @Description 重新生成全局节点发现引导令牌，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=node.BootstrapView} "新引导令牌"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/bootstrap-token/rotate [post]
func RotateBootstrapTokenHandler(c *gin.Context) {
	view, err := RotateBootstrapToken(c.Request.Context())
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// GetAgentReleaseHandler returns the latest agent release for a node.
// @Summary 获取节点发布信息
// @Description 按节点类型返回指定发布渠道的最新版本，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Param channel query string false "发布渠道"
// @Success 200 {object} response.Any{data=node.AgentReleaseInfo} "节点发布信息"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/agent-release [get]
func GetAgentReleaseHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	release, err := GetAgentRelease(c.Request.Context(), id, c.Query("channel"))
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(release))
}

// RequestAgentUpdateHandler requests agent self-update on a node.
// @Summary 请求更新节点
// @Description 为指定节点登记更新请求，边缘节点的请求固定到目标版本，需要管理员权限
// @Tags openflare-node
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Param body body node.AgentUpdateInput false "更新参数（可选）"
// @Success 200 {object} response.Any{data=node.View} "更新请求已登记"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/agent-update [post]
func RequestAgentUpdateHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var request AgentUpdateInput
	if c.Request.ContentLength > 0 {
		if err := bindOptionalJSON(c.Request.Body, &request); err != nil {
			response.AbortBadRequest(c, "invalid parameters")
			return
		}
	}
	view, err := RequestAgentUpdate(c.Request.Context(), id, request)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// RequestEdgeRestartHandler requests edge runtime restart on a node.
// @Summary 请求重启 OpenFlare Edge
// @Description 向指定节点下发 OpenFlare Edge 重启指令，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Success 200 {object} response.Any{data=node.View} "重启请求已下发"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/edge-restart [post]
func RequestEdgeRestartHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := RequestEdgeRestart(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// RequestForceSyncHandler requests force sync on a node.
// @Summary 请求强制同步配置
// @Description 向指定节点下发强制同步当前活跃配置的指令，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Success 200 {object} response.Any{data=node.View} "同步请求已下发"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/force-sync [post]
func RequestForceSyncHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := RequestForceSync(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// StreamFleetObservabilityHandler streams fleet-wide edge node observability snapshots via SSE.
// @Summary 订阅边缘节点群组观察流
// @Description 通过 SSE 推送边缘节点在线率、请求成功率、实时 RPS、平均与 P95 响应延迟及主机资源水位趋势（首帧立即推送，每 10 秒刷新，每 15 秒心跳，5 分钟后由浏览器重连复验鉴权）。需要管理员权限。
// @Tags openflare-node
// @Produce text/event-stream
// @Security SessionCookie
// @Param range query string false "统计窗口（1h、6h、24h、7d 或 30d，默认 24h）"
// @Param geo query string false "按节点地理位置精确筛选"
// @Success 200 {string} string "SSE 节点群组观察事件流"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/observability/events [get]
func StreamFleetObservabilityHandler(c *gin.Context) {
	var query FleetObservabilityQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.AbortBadRequest(c, errInvalidNodeObservabilityQuery)
		return
	}
	ctx := c.Request.Context()
	initial, err := GetFleetObservability(ctx, query)
	if handleLogicError(c, err) {
		return
	}
	send, closeStream := httpx.EventStream(c)
	defer closeStream()
	streamObservabilityUpdates(ctx, "observability", initial, send, func(readCtx context.Context) (any, error) {
		return GetFleetObservability(readCtx, query)
	})
}

// StreamNodeObservabilityHandler streams single-node observability snapshots via SSE.
// @Summary 订阅单节点观察详情流
// @Description 通过 SSE 推送指定节点的实时指标快照、健康事件与趋势数据，需要管理员权限
// @Tags openflare-node
// @Produce text/event-stream
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Param hours query int false "统计时间范围（小时，最大 720）"
// @Param limit query int false "返回记录数量上限"
// @Param realtime query bool false "实时模式（近 30 分钟高分辨率快照）"
// @Success 200 {string} string "SSE 单节点观察事件流"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/observability/events [get]
func StreamNodeObservabilityHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var query ObservabilityQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.AbortBadRequest(c, "invalid parameters")
		return
	}
	ctx := c.Request.Context()
	initial, err := GetObservability(ctx, id, query)
	if handleLogicError(c, err) {
		return
	}
	send, closeStream := httpx.EventStream(c)
	defer closeStream()
	streamObservabilityUpdates(ctx, "node-observability", initial, send, func(readCtx context.Context) (any, error) {
		return GetObservability(readCtx, id, query)
	})
}

// GetObservabilityHandler returns node observability details.
// @Summary 获取节点可观测性数据
// @Description 返回指定节点的指标、健康事件与流量分析数据，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Param hours query int false "统计时间范围（小时，最大 720）"
// @Param limit query int false "返回记录数量上限"
// @Param realtime query bool false "实时模式（近 30 分钟高分辨率快照）"
// @Success 200 {object} response.Any{data=node.ObservabilityView} "可观测性数据"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/observability [get]
func GetObservabilityHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var query ObservabilityQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.AbortBadRequest(c, "invalid parameters")
		return
	}
	view, err := GetObservability(c.Request.Context(), id, query)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// CleanupHealthEventsHandler cleans up node health events.
// @Summary 清理节点健康事件
// @Description 清理指定节点的历史健康事件记录，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Success 200 {object} response.Any{data=node.HealthEventCleanupResult} "清理结果"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/observability/cleanup [post]
func CleanupHealthEventsHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	result, err := CleanupHealthEvents(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}

func bindOptionalJSON(body io.Reader, target any) error {
	if err := json.NewDecoder(body).Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// ListNodePageHandler lists a bounded page of nodes.
// @Summary 获取分页节点列表
// @Description 返回分页节点和筛选后的总数；旧版 /nodes 列表接口保持兼容，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param page query int false "页码（默认 1）"
// @Param page_size query int false "每页数量（默认 20，最大 100）"
// @Param search query string false "名称、节点标识、IP、地区或操作系统名称的字面子串（最多 256 字节）"
// @Param status query string false "pending、online、offline 或 quarantined"
// @Param node_type query string false "节点类型（edge_node 或 compute_node）"
// @Param include_monitoring query bool false "包含系统名称、最新资源快照及近期延迟样本"
// @Success 200 {object} response.Any{data=node.ListResult} "节点分页"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限"
// @Failure 500 {object} response.Any "查询失败"
// @Router /api/v1/d/nodes/page [get]
func ListNodePageHandler(c *gin.Context) {
	var query ListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.AbortBadRequest(c, errInvalidNodeListQuery)
		return
	}
	normalized, err := normalizeListQuery(query)
	if err != nil {
		response.AbortBadRequest(c, errInvalidNodeListQuery)
		return
	}
	result, err := ListPage(c.Request.Context(), normalized)
	if err != nil {
		logger.ErrorF(c.Request.Context(), "Failed to list node page: %v", err)
		response.AbortInternal(c, errListNodesFailed)
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}

// GetNodeHandler returns a single node.
// @Summary 获取节点详情
// @Description 返回指定节点及最新配置下发记录，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Success 200 {object} response.Any{data=node.View} "节点详情"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "查询失败"
// @Router /api/v1/d/nodes/{id} [get]
func GetNodeHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := GetNode(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// GetCertificateDeliveriesHandler lists TLS private-key deliveries audited for a node.
// @Summary 获取节点证书密钥下发记录
// @Description 返回控制面向指定节点内存下发过的 TLS 证书密钥审计台账，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Success 200 {object} response.Any{data=[]node.CertificateDeliveryView} "下发审计记录"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/certificate-deliveries [get]
func GetCertificateDeliveriesHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	views, err := ListNodeCertificateDeliveries(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(views))
}

// QuarantineNodeHandler isolates a compromised or suspect edge node.
// @Summary 紧急隔离节点
// @Description 轮换并吊销节点接入令牌、断开 WebSocket、触发 DNS 备用节点切换，并按需重签且吊销受影响的 ACME 证书，需要管理员权限
// @Tags openflare-node
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Param body body node.QuarantineInput false "隔离参数（可选）"
// @Success 200 {object} response.Any{data=node.QuarantineResult} "隔离结果"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/quarantine [post]
func QuarantineNodeHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input QuarantineInput
	if c.Request.ContentLength > 0 {
		if err := bindOptionalJSON(c.Request.Body, &input); err != nil {
			response.AbortBadRequest(c, "invalid parameters")
			return
		}
	}
	result, err := QuarantineNode(c.Request.Context(), id, input)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}

// UnquarantineNodeHandler clears node quarantine and issues a fresh access token.
// @Summary 解除节点隔离并重置令牌
// @Description 清除节点隔离状态并生成全新的接入令牌以供重建节点使用，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "节点 ID"
// @Success 200 {object} response.Any{data=node.View} "解除隔离后的节点"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或节点不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/nodes/{id}/unquarantine [post]
func UnquarantineNodeHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	view, err := UnquarantineNode(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}
