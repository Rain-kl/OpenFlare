// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	_ "github.com/Rain-kl/OpenFlare/internal/controlplane/publication" // Swagger response schema.

	ofexec "github.com/Rain-kl/OpenFlare/internal/apps/openflare/exec"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/ping"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func abortAgentError(c *gin.Context, err error) bool {
	return abortAgentErrorWithContext(c.Request.Context(), c, err)
}

func abortAgentErrorWithContext(ctx context.Context, c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	var ae *agentError
	if errors.As(err, &ae) {
		if ae.status == http.StatusForbidden && ae.msg == errNodeQuarantined {
			c.Header(agentQuarantinedHeader, agentQuarantinedHeaderTrue)
		}
		switch ae.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, ae.msg)
		case http.StatusUnauthorized:
			response.AbortUnauthorized(c, ae.msg)
		case http.StatusForbidden:
			response.AbortForbidden(c, ae.msg)
		case http.StatusNotFound:
			response.AbortNotFound(c, ae.msg)
		case http.StatusConflict:
			response.AbortConflict(c, ae.msg)
		default:
			response.AbortInternal(c, errAgentOperationFailed)
		}
		return true
	}
	logger.ErrorF(ctx, "[Agent] API failed: %v", err)
	response.AbortInternal(c, errAgentOperationFailed)
	return true
}

// Reject retired envelopes, even when mixed with valid batches. Ignoring
// unknown JSON fields would otherwise turn a partial upload into a success.
func bindEdgeReport(c *gin.Context) (*protocol.RegisterNodeRequest, bool) {
	var report struct {
		protocol.RegisterNodeRequest
		Direct   json.RawMessage `json:"access_logs"`
		Buffered json.RawMessage `json:"buffered"`
	}
	if !httpx.BindJSON(c, &report) {
		return nil, false
	}
	if report.Direct != nil || report.Buffered != nil {
		response.AbortBadRequest(c, errEdgeSchemaUnsupported)
		return nil, false
	}
	report.IP = resolveReportedNodeIP(report.IP, requestClientIP(c))
	return &report.RegisterNodeRequest, true
}

// RegisterHandler registers or discovers an agent node.
// @Summary 注册或发现 Agent 节点
// @Description 使用节点 access token 重新注册，或使用全局 discovery token 发现新节点；请求头需携带 X-Agent-Token。
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body protocol.RegisterNodeRequest true "schema_version=3，access_log_batches 为 []；registration_key 为首次注册重试凭证"
// @Success 200 {object} response.Any{data=protocol.RegisterNodeResponse} "注册成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "节点已隔离"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/nodes/register [post]
func RegisterHandler(c *gin.Context) {
	request, ok := bindEdgeReport(c)
	if !ok {
		return
	}
	if len(request.AccessLogBatches) != 0 || request.AccessLogDetails != nil {
		response.AbortBadRequest(c, errAccessBatchInvalid)
		return
	}
	payload := request.NodePayload
	var (
		result *protocol.RegisterNodeResponse
		err    error
	)
	if authNode, ok := NodeFromContext(c); ok {
		result, err = RegisterWithAccessToken(c.Request.Context(), authNode, payload)
	} else {
		result, err = RegisterWithDiscovery(c.Request.Context(), payload, request.RegistrationKey)
	}
	if abortAgentError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}

// HeartbeatHandler records agent heartbeat state.
// @Summary Agent 心跳上报
// @Description 上报节点状态、指标、健康事件与可选执行器容量，返回远程控制配置与活跃配置元信息。
// @Description schema_version=3，必须提交 access_log_batches 数组（空闲时为 []）。仅移除 access_log_receipts 中已确认的本次批次。
// @Description retry_health_events 为 true 时，健康事件写入失败，下一次心跳需重报未确认的升级结果。
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body protocol.NodePayload true "心跳数据"
// @Success 200 {object} response.Any{data=agent.HeartbeatResponse} "心跳成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "节点已隔离"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/nodes/heartbeat [post]
func HeartbeatHandler(c *gin.Context) {
	report, ok := bindEdgeReport(c)
	if !ok {
		return
	}
	authNode, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}

	heartbeat, err := HeartbeatNode(c.Request.Context(), authNode, report.NodePayload)
	if abortAgentError(c, err) {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, response.OK(heartbeat))
}

// ReportApplyLogHandler records an agent apply log entry.
// @Summary 上报配置应用日志
// @Description 记录 Agent 配置下发与应用结果
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body protocol.ApplyLogPayload true "应用日志"
// @Success 200 {object} response.Any{data=publication.ApplyLog} "日志记录"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/apply-logs [post]
func ReportApplyLogHandler(c *gin.Context) {
	var payload protocol.ApplyLogPayload
	if !httpx.BindJSON(c, &payload) {
		return
	}
	if authNode, ok := NodeFromContext(c); ok {
		payload.NodeID = authNode.NodeID
		payload.Engine = authNode.Engine
	}
	log, err := ReportApplyLog(c.Request.Context(), payload)
	if abortAgentError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(log))
}

// GetPagesProjectLatestHashHandler returns the hash of a project's currently active deployment.
// @Summary 查询 Pages 项目最新激活部署哈希
// @Description 按项目 ID 返回当前激活部署的包哈希（类似 latest 指针），Agent 无需关心具体部署 ID
// @Tags openflare-agent
// @Produce json
// @Security AgentTokenAuth
// @Param project_id path int true "Pages 项目 ID"
// @Success 200 {object} response.Any{data=protocol.PagesProjectLatestHashResponse}
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "资源不在节点发布范围内"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/pages/projects/{project_id}/latest/hash [get]
func GetPagesProjectLatestHashHandler(c *gin.Context) {
	projectID, ok := pagesUintParam(c, "project_id")
	if !ok {
		return
	}

	ctx := db.WithPrimaryReads(c.Request.Context())
	if !allowPagesProject(ctx, c, projectID) {
		return
	}
	metadata, err := pages.GetProjectLatestPackageMetadata(ctx, publication.ActiveSiteSnapshot, projectID)
	if abortAgentError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(protocol.PagesProjectLatestHashResponse{
		ProjectID:       projectID,
		DeploymentID:    metadata.DeploymentID,
		Hash:            metadata.Hash,
		PackageSize:     metadata.PackageSize,
		FileCount:       metadata.FileCount,
		TotalSize:       metadata.TotalSize,
		ReleaseSequence: metadata.ReleaseSequence,
		ModifiedUnix:    metadata.ModifiedUnix,
		OFPD:            metadata.OFPD,
		OFPDRelease:     metadata.OFPDRelease,
	}))
}

// DownloadPagesProjectLatestPackageHandler streams the active deployment package for a project.
// @Summary 下载 Pages 项目最新激活部署包
// @Description 按项目 ID 下载当前激活部署的压缩包，供 Agent 边缘分发
// @Tags openflare-agent
// @Produce application/octet-stream
// @Security AgentTokenAuth
// @Param project_id path int true "Pages 项目 ID"
// @Param If-Match header string false "部署包 SHA-256 强 ETag，读取区间时必填"
// @Param Range header string false "单个明确的字节区间，例如 bytes=0-65535，最大 8 MiB"
// @Success 200 {file} binary "部署包文件"
// @Success 206 {file} binary "指定区间的原始包字节"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "资源不在节点发布范围内"
// @Failure 412 {object} response.Any "部署包版本校验失败"
// @Failure 416 {object} response.Any "字节区间不符合约束"
// @Failure 500 {object} response.Any "内部错误"
// @Failure 501 {object} response.Any "存储后端不支持区间读取"
// @Router /api/v1/agent/pages/projects/{project_id}/latest/package [get]
func DownloadPagesProjectLatestPackageHandler(c *gin.Context) {
	projectID, ok := pagesUintParam(c, "project_id")
	if !ok {
		return
	}

	ctx := db.WithPrimaryReads(c.Request.Context())
	if !allowPagesProject(ctx, c, projectID) {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	if guard, span := c.GetHeader("If-Match"), c.GetHeader("Range"); guard != "" || span != "" {
		downloadPinnedPagesPackage(ctx, c, projectID, guard, span)
		return
	}
	packageObj, err := pages.OpenProjectLatestPackage(ctx, publication.ActiveSiteSnapshot, projectID)
	if abortAgentError(c, err) {
		return
	}
	defer func() { _ = packageObj.Body.Close() }()
	c.Header("Content-Disposition", "attachment; filename="+packageObj.FileName)
	if packageObj.ContentType != "" {
		c.Header("Content-Type", packageObj.ContentType)
	}
	c.DataFromReader(http.StatusOK, packageObj.ContentLength, packageObj.ContentType, packageObj.Body, nil)
}

func downloadPinnedPagesPackage(ctx context.Context, c *gin.Context, projectID uint, validator, span string) {
	pkg, err := pages.OpenPinnedProjectPackage(ctx, publication.ActiveSiteSnapshot, projectID, validator, span)
	writePinnedPagesPackage(ctx, c, pkg, err)
}

// DownloadPagesOFPDHandler streams an interval from one fixed deployment.
// @Summary 读取固定 Pages 部署的 OFPD 区间
// @Tags openflare-agent
// @Produce application/octet-stream,json
// @Security AgentTokenAuth
// @Param project_id path int true "Pages 项目 ID"
// @Param deployment_id path int true "固定部署 ID"
// @Param If-Match header string true "OFPD 文件 SHA-256 强 ETag"
// @Param Range header string false "读取内容时必填，单个明确的字节区间，最大 8 MiB"
// @Param origin query int false "设为 1 获取固定版本的短期存储读取地址"
// @Success 200 {object} response.Any{data=protocol.PagesOrigin} "短期存储读取地址"
// @Success 206 {file} binary "区间的原始 OFPD 字节"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "资源不在节点发布范围内"
// @Failure 404 {object} response.Any "部署产物不可用"
// @Failure 412 {object} response.Any "OFPD 版本校验失败"
// @Failure 416 {object} response.Any "字节区间不符合约束"
// @Failure 500 {object} response.Any "内部错误"
// @Failure 501 {object} response.Any "存储后端不支持区间读取"
// @Router /api/v1/agent/pages/projects/{project_id}/deployments/{deployment_id}/ofpd [get]
func DownloadPagesOFPDHandler(c *gin.Context) {
	projectID, ok := pagesUintParam(c, "project_id")
	if !ok {
		return
	}
	deploymentID, ok := pagesUintParam(c, "deployment_id")
	if !ok {
		return
	}
	ctx := db.WithPrimaryReads(c.Request.Context())
	if !allowPagesProject(ctx, c, projectID) {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	if c.Query("origin") == "1" {
		origin, err := pages.PresignPinnedOFPD(ctx, projectID, deploymentID, c.GetHeader("If-Match"))
		if !abortPinnedPagesError(ctx, c, pages.PinnedPackage{}, err) {
			c.JSON(http.StatusOK, response.OK(origin))
		}
		return
	}
	pkg, err := pages.OpenPinnedOFPD(ctx, projectID, deploymentID, c.GetHeader("If-Match"), c.GetHeader("Range"))
	writePinnedPagesPackage(ctx, c, pkg, err)
}

func writePinnedPagesPackage(ctx context.Context, c *gin.Context, pkg pages.PinnedPackage, err error) {
	if abortPinnedPagesError(ctx, c, pkg, err) {
		return
	}
	defer func() { _ = pkg.Body.Close() }()
	status := http.StatusOK
	c.Header("ETag", pkg.ETag)
	c.Header("Content-Disposition", "attachment; filename="+pkg.FileName)
	if pkg.ContentRange != "" {
		c.Header("Content-Range", pkg.ContentRange)
		c.Header("Accept-Ranges", "bytes")
		status = http.StatusPartialContent
	}
	c.DataFromReader(status, pkg.ContentLength, pkg.ContentType, pkg.Body, nil)
}

func abortPinnedPagesError(ctx context.Context, c *gin.Context, pkg pages.PinnedPackage, err error) bool {
	switch {
	case errors.Is(err, pages.ErrOFPDUnavailable):
		response.AbortNotFound(c, errPagesDeliveryUnavailable)
		return true
	case errors.Is(err, pages.ErrPackageVersionMismatch):
		response.AbortWithError(c, http.StatusPreconditionFailed, errPagesPackageVersionMismatch)
		return true
	case errors.Is(err, pages.ErrPackageRangeInvalid):
		c.Header("Content-Range", pkg.ContentRange)
		response.AbortWithError(c, http.StatusRequestedRangeNotSatisfiable, errPagesPackageRangeInvalid)
		return true
	case errors.Is(err, pages.ErrPackageRangeUnsupported):
		response.AbortWithError(c, http.StatusNotImplemented, errPagesPackageRangeUnsupported)
		return true
	}
	return abortAgentErrorWithContext(ctx, c, err)
}

func allowPagesProject(ctx context.Context, c *gin.Context, projectID uint) bool {
	node, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return false
	}
	if node.Engine != enginePingora {
		response.AbortForbidden(c, errPingoraNodeRequired)
		return false
	}
	allowed, err := edgePagesProjectAllowed(ctx, node.OwnerUserID, projectID)
	if abortAgentErrorWithContext(ctx, c, err) {
		return false
	}
	if !allowed {
		response.AbortForbidden(c, errEdgeResourceOutsideRelease)
		return false
	}
	return true
}

func pagesUintParam(c *gin.Context, name string) (uint, bool) {
	return httpx.NamedIDParam(c, name)
}

// ReportPingResultHandler records a latency probe measurement reported over HTTP fallback.
// @Summary 上报延迟检测结果
// @Description Agent 通过 HTTP 回落上报单次 ICMP/TCP/HTTP 延迟检测结果；请求头需携带 X-Agent-Token
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body protocol.PingResultPayload true "延迟检测结果"
// @Success 200 {object} response.Any "上报成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/ping/result [post]
func ReportPingResultHandler(c *gin.Context) {
	authNode, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	var payload protocol.PingResultPayload
	if !httpx.BindJSON(c, &payload) {
		return
	}
	if err := ping.RecordResultWithError(c.Request.Context(), authNode.NodeID, payload); err != nil {
		if ping.IsValidationError(err) {
			response.AbortBadRequest(c, err.Error())
			return
		}
		logger.ErrorF(c.Request.Context(), "[Agent] record ping result for node %s failed: %v", authNode.NodeID, err)
		response.AbortInternal(c, "failed to record ping result")
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// ReportNetProbeResultHandler records a network diagnostic probe result reported over HTTP fallback.
// @Summary 上报网络诊断探测结果
// @Description Agent 通过 HTTP 回落上报批量 Ping/TCPing、路由追踪或 DNS 探测结果；请求头需携带 X-Agent-Token
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body protocol.NetProbeResultPayload true "网络探测结果"
// @Success 200 {object} response.Any "上报成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/net-probe/result [post]
func ReportNetProbeResultHandler(c *gin.Context) {
	authNode, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	var payload protocol.NetProbeResultPayload
	if !httpx.BindJSON(c, &payload) {
		return
	}
	if strings.TrimSpace(payload.ProbeID) == "" {
		response.AbortBadRequest(c, "probe_id is required")
		return
	}
	websocket.HandleNetProbeResult(c.Request.Context(), authNode.NodeID, payload)
	c.JSON(http.StatusOK, response.OKNil())
}

// ReportExecResultHandler records a node's remote command execution result.
// @Summary 上报远程执行结果
// @Description Agent 上报远程 Shell 命令的执行输出与退出码；请求头需携带 X-Agent-Token
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body protocol.RemoteExecResultPayload true "远程执行结果"
// @Success 200 {object} response.Any "上报成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 404 {object} response.Any "任务不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/exec/result [post]
func ReportExecResultHandler(c *gin.Context) {
	authNode, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	var payload protocol.RemoteExecResultPayload
	if !httpx.BindJSON(c, &payload) {
		return
	}
	if err := ofexec.RecordResult(c.Request.Context(), authNode.NodeID, payload); err != nil {
		switch {
		case errors.Is(err, ofexec.ErrTaskNotFound), errors.Is(err, gorm.ErrRecordNotFound):
			response.AbortNotFound(c, "remote execution task was not found")
		case ofexec.IsValidationError(err):
			response.AbortBadRequest(c, err.Error())
		default:
			logger.ErrorF(c.Request.Context(), "[Agent] record exec result for node %s failed: %v", authNode.NodeID, err)
			response.AbortInternal(c, "failed to record remote execution result")
		}
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// WebSocketHandler upgrades an authenticated agent websocket connection.
// @Summary Agent WebSocket 连接
// @Description 升级为 WebSocket 长连接，用于实时推送配置同步、WAF IP 组等指令；需携带 X-Agent-Token
// @Tags openflare-agent
// @Security AgentTokenAuth
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/ws [get]
func WebSocketHandler(c *gin.Context) {
	authNode, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	if authNode.Engine != enginePingora {
		response.AbortForbidden(c, errPingoraNodeRequired)
		return
	}
	websocket.ServeAgent(c, authNode.NodeID)
}

func requestClientIP(c *gin.Context) string {
	if ip := strings.TrimSpace(c.ClientIP()); ip != "" {
		return ip
	}
	return c.Request.RemoteAddr
}
