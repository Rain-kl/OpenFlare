// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/compute"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	computeKey           = "compute.v1"
	computeOnboardingKey = "compute_onboarding.v1"
)

type computeHeartbeatInput struct {
	Version           string                                 `json:"version" binding:"required"`
	ConfigSyncVersion int                                    `json:"config_sync_version" binding:"required"`
	Profile           *protocol.NodeSystemProfile            `json:"profile,omitempty"`
	HostMetrics       *protocol.NodeMetricSnapshot           `json:"host_metrics,omitempty"`
	ComputeCapacity   *model.ComputeCapacity                 `json:"compute_capacity,omitempty"`
	ComputeMetrics    []analytics.ComputeExecutionSample     `json:"compute_metrics,omitempty"`
	EdgeIngress       bool                                   `json:"edge_ingress_supported,omitempty"`
	HostFingerprint   string                                 `json:"host_fingerprint,omitempty"`
	InvokeSocketPath  string                                 `json:"invoke_socket_path,omitempty"`
	InvokeSocketReady *bool                                  `json:"invoke_socket_ready,omitempty"`
	ConnectedRelays   []protocol.ComputeConnectedRelayReport `json:"connected_relays,omitempty"`
}

// applyComputeCapacity clears the previous sample whenever the executor stops reporting.
func applyComputeCapacity(ctx context.Context, node *model.OpenFlareNode, payload protocol.NodePayload) {
	node.ComputeCapacityJSON, node.ComputeCapacityAt = "", nil
	sample := payload.ComputeCapacity
	if sample != nil && (sample.Runtime != computepackage.RuntimeWASIHTTP || !sample.Valid()) {
		logger.WarnF(ctx, "ignored invalid compute capacity from node %s", node.NodeID)
		sample = nil
	}
	if sample == nil || !payload.ComputeExecutorSupported {
		return
	}
	report := *sample
	report.Benchmark = sample.CurrentBenchmark(*node.LastSeenAt)
	encoded, err := json.Marshal(report)
	if err != nil {
		logger.ErrorF(ctx, "encode compute capacity for node %s: %v", node.NodeID, err)
		return
	}
	receivedAt := node.LastSeenAt.UTC()
	node.ComputeCapacityJSON, node.ComputeCapacityAt = string(encoded), &receivedAt
}

func computeHeartbeat(ctx context.Context, authNode *model.OpenFlareNode, input computeHeartbeatInput, clientIP string) (*protocol.ConfigManifest, error) {
	ctx = db.WithPrimaryReads(ctx)
	if authNode.NodeType != model.OpenFlareComputeNodeType {
		return nil, newAgentError(http.StatusForbidden, errComputeNodeRequired)
	}
	invokeSocketPath := strings.TrimSpace(input.InvokeSocketPath)
	if input.InvokeSocketReady != nil && !*input.InvokeSocketReady {
		invokeSocketPath = ""
	}
	payload := normalizeNodePayload(protocol.NodePayload{
		IP: resolveReportedNodeIP("", clientIP), Engine: enginePingora,
		ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: input.ConfigSyncVersion,
		Version: input.Version, Profile: input.Profile, HostMetrics: input.HostMetrics,
		ComputeCapacity: input.ComputeCapacity, ComputeMetrics: input.ComputeMetrics,
		ComputeExecutorSupported: true,
		HostFingerprint:          input.HostFingerprint,
		ComputeInvokeSocket:      invokeSocketPath,
	})
	if err := validateNodePayload(payload); err != nil {
		return nil, newAgentValidationError(err.Error())
	}
	node, err := LoadHeartbeatNode(ctx, authNode)
	if err != nil {
		return nil, err
	}
	if node.IsQuarantined() {
		return nil, newAgentError(http.StatusForbidden, errNodeQuarantined)
	}
	previous := *node
	applyNodeRuntime(ctx, node, payload, true)
	updateNodeCapability(ctx, node, protocol.ComputeEdgeIngressCapability, input.EdgeIngress)

	if err := persistNodeRuntime(ctx, &previous, node); err != nil {
		return nil, err
	}
	PersistHeartbeatObservability(ctx, node.NodeID, payload, *node.LastSeenAt)
	recordComputeMetrics(ctx, node, payload.ComputeMetrics, *node.LastSeenAt)
	if err := persistComputeConnectedRelays(ctx, node.ID, input.ConnectedRelays, *node.LastSeenAt); err != nil {
		logger.ErrorF(ctx, "persist compute relay heartbeat for node %s: %v", node.NodeID, err)
	}
	if err := repository.ReconcileComputeTargets(ctx, node); err != nil {
		return nil, err
	}

	resources, err := describeComputeAssignments(ctx, node)
	if err != nil {
		return nil, err
	}
	manifestResources := map[string]protocol.ConfigResource{computeKey: resources[computeKey].ConfigResource}
	if directive, err := compute.EvaluateComputeOnboarding(ctx, node, *node.LastSeenAt); err != nil {
		logger.ErrorF(ctx, "evaluate compute onboarding for node %s: %v", node.NodeID, err)
	} else if onboardingRes, encErr := inlineResource(directive, ""); encErr == nil {
		manifestResources[computeOnboardingKey] = onboardingRes.ConfigResource
	}
	return &protocol.ConfigManifest{
		Version:   protocol.EdgeConfigSyncVersion,
		Resources: manifestResources,
	}, nil
}

func persistComputeConnectedRelays(ctx context.Context, computeNodeID uint, items []protocol.ComputeConnectedRelayReport, now time.Time) error {
	rttByRelay := make(map[uint]int64, len(items))
	streamsByRelay := make(map[uint]int64, len(items))
	errorsByRelay := make(map[uint]string, len(items))
	for _, item := range items {
		if item.RelayID < protocol.EdgeAttachmentTargetBase {
			continue
		}
		edgeID := item.RelayID - protocol.EdgeAttachmentTargetBase
		if strings.TrimSpace(item.LastError) != "" && strings.EqualFold(strings.TrimSpace(item.State), "failed") {
			errorsByRelay[edgeID] = strings.TrimSpace(item.LastError)
			continue
		}
		rttByRelay[edgeID] = max(0, item.RTTMs)
		streamsByRelay[edgeID] = max(0, item.ActiveStreams)
		if errText := strings.TrimSpace(item.LastError); errText != "" {
			errorsByRelay[edgeID] = errText
		}
	}
	return repository.UpdateComputeHeartbeatEdgeStates(ctx, computeNodeID, now, rttByRelay, streamsByRelay, errorsByRelay)
}

// ComputeHeartbeatHandler returns only the standalone node's compute assignments and onboarding directives.
// @Summary 独立计算节点心跳
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body agent.computeHeartbeatInput true "Agent 版本、节点资源、执行器容量与接入状态"
// @Success 200 {object} response.Any{data=protocol.ConfigManifest}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/heartbeat [post]
func ComputeHeartbeatHandler(c *gin.Context) {
	var input computeHeartbeatInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	node, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	manifest, err := computeHeartbeat(c.Request.Context(), node, input, requestClientIP(c))
	if abortAgentError(c, err) {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, response.OK(manifest))
}

// NegotiateComputeRelaysHandler issues Noise attachment grants between a Compute node and Edge.
// @Summary 协商计算节点到 Edge 的接入会话
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body protocol.ComputeRelayNegotiateRequest true "计算节点探测到的可用 Edge 列表"
// @Success 200 {object} response.Any{data=protocol.ComputeRelayNegotiateResponse}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/relays/negotiate [post]
func NegotiateComputeRelaysHandler(c *gin.Context) {
	var input protocol.ComputeRelayNegotiateRequest
	if !httpx.BindJSON(c, &input) {
		return
	}
	authNode, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	if authNode.NodeType != model.OpenFlareComputeNodeType {
		response.AbortForbidden(c, errComputeNodeRequired)
		return
	}
	current, err := LoadHeartbeatNode(db.WithPrimaryReads(c.Request.Context()), authNode)
	if abortAgentError(c, err) {
		return
	}
	if current.IsQuarantined() {
		response.AbortForbidden(c, errNodeQuarantined)
		return
	}
	resp, err := compute.NegotiateComputeRelays(c.Request.Context(), current, input)
	if err != nil {
		if errors.Is(err, compute.ErrInvalidRelayRequest) {
			response.AbortBadRequest(c, compute.ErrInvalidRelayRequest.Error())
			return
		}
		logger.ErrorF(c.Request.Context(), "negotiate compute relays for node %s: %v", current.NodeID, err)
		response.AbortInternal(c, errAgentOperationFailed)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, response.OK(resp))
}

// PullComputeAssignmentsHandler reads a private node's assignments by checksum.
// @Summary 拉取内网计算节点的部署任务
// @Tags openflare-agent
// @Produce json
// @Security AgentTokenAuth
// @Param sha256 query string true "计算任务目录 SHA-256"
// @Success 200 {array} model.ComputeAssignment
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/assignments [get]
func PullComputeAssignmentsHandler(c *gin.Context) {
	node, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	if node.NodeType != model.OpenFlareComputeNodeType {
		response.AbortForbidden(c, errComputeNodeRequired)
		return
	}
	pullConfigResponse(c, node, computeKey)
}

// ReportComputeRuntimeLogsHandler forwards application stdout and stderr from an executor.
// @Summary 转发边缘计算应用运行日志
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param body body []protocol.ComputeRuntimeLog true "最多 16 条应用输出"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/runtime-logs [post]
func ReportComputeRuntimeLogsHandler(c *gin.Context) {
	const maxRuntimeLogBatchSize = 128 << 10
	const maxRuntimeLogEntries = 16
	node, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return
	}
	node, ok = requireComputeExecutor(c, node)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRuntimeLogBatchSize)
	var entries []protocol.ComputeRuntimeLog
	if !httpx.BindJSON(c, &entries) {
		return
	}
	if len(entries) == 0 || len(entries) > maxRuntimeLogEntries {
		response.AbortBadRequest(c, "invalidComputeRuntimeLogs")
		return
	}
	if err := compute.ForwardRuntimeLogs(c.Request.Context(), node, entries); err != nil {
		logger.ErrorF(c.Request.Context(), "forward compute runtime logs for node %s: %v", node.NodeID, err)
		response.AbortInternal(c, errAgentOperationFailed)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

func describeComputeAssignments(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if !node.HasCapability(protocol.ComputeExecutorCapability) {
		return nil, nil
	}
	assignments, err := repository.ListComputeAssignments(ctx, node)
	if err != nil {
		return nil, err
	}
	resource, err := inlineResource(assignments, "")
	return map[string]configResource{computeKey: resource}, err
}

// DownloadComputePackageHandler streams the authorized immutable deployment ZIP.
// @Summary 下载已分配的边缘计算部署包
// @Tags openflare-agent
// @Produce application/zip
// @Security AgentTokenAuth
// @Param project_id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Param revision query int true "准备修订号"
// @Success 200 {file} file
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/projects/{project_id}/deployments/{deployment_id}/package [get]
func DownloadComputePackageHandler(c *gin.Context) {
	endpoint, ok := bindComputeEndpoint(c)
	if !ok {
		return
	}
	revision, err := strconv.ParseUint(c.Query("revision"), 10, 63)
	if err != nil || revision == 0 {
		response.AbortBadRequest(c, "invalidComputeRevision")
		return
	}
	opened, err := compute.OpenDeploymentPackage(c.Request.Context(), endpoint.node, endpoint.projectID, endpoint.deploymentID, revision)
	if err != nil {
		abortComputeOperation(c, err)
		return
	}
	defer func() {
		if err := opened.Body.Close(); err != nil {
			logger.WarnF(c.Request.Context(), "close compute package %d: %v", endpoint.deploymentID, err)
		}
	}()
	c.Header("Cache-Control", "private, no-store")
	c.Header("ETag", `"`+opened.Upload.Hash+`"`)
	c.DataFromReader(http.StatusOK, opened.ContentLength, "application/zip", opened.Body, nil)
}

// ClaimComputePreparationHandler fences the previous execution attempt.
// @Summary 领取指定计算部署的准备任务
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param project_id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Param body body protocol.ComputePreparationClaim true "准备修订号和上一次执行尝试编号"
// @Success 200 {object} response.Any{data=protocol.ComputePreparationAttempt}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/projects/{project_id}/deployments/{deployment_id}/claim [post]
func ClaimComputePreparationHandler(c *gin.Context) {
	endpoint, ok := bindComputeEndpoint(c)
	if !ok {
		return
	}
	var claim protocol.ComputePreparationClaim
	if c.ShouldBindJSON(&claim) != nil {
		response.AbortBadRequest(c, "invalidComputePreparationClaim")
		return
	}
	attempt, err := repository.ClaimComputePreparation(c.Request.Context(), endpoint.node, endpoint.projectID, endpoint.deploymentID, claim.Revision, *claim.PreviousAttempt)
	if err != nil {
		abortComputeOperation(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(protocol.ComputePreparationAttempt{Attempt: attempt}))
}

// ReportComputeReadinessHandler updates the current attempt's readiness lease.
// @Summary 上报边缘计算部署就绪状态
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param project_id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Param body body protocol.ComputeReadiness true "准备修订号、领取编号、报告序号与就绪状态"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/projects/{project_id}/deployments/{deployment_id}/readiness [post]
func ReportComputeReadinessHandler(c *gin.Context) {
	endpoint, ok := bindComputeEndpoint(c)
	if !ok {
		return
	}
	var status protocol.ComputeReadiness
	if c.ShouldBindJSON(&status) != nil {
		response.AbortBadRequest(c, "invalidComputeReadiness")
		return
	}
	if err := compute.ReportReadiness(c.Request.Context(), endpoint.node, endpoint.projectID, endpoint.deploymentID, status.Revision, status.Attempt, status.Sequence, *status.Ready); err != nil {
		abortComputeOperation(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

type computeEndpoint struct {
	node                    *model.OpenFlareNode
	projectID, deploymentID uint
}

func bindComputeEndpoint(c *gin.Context) (computeEndpoint, bool) {
	node, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return computeEndpoint{}, false
	}
	projectID, ok := httpx.NamedIDParam(c, "project_id")
	if !ok {
		return computeEndpoint{}, false
	}
	deploymentID, ok := httpx.NamedIDParam(c, "deployment_id")
	if !ok {
		return computeEndpoint{}, false
	}
	node, ok = requireComputeExecutor(c, node)
	return computeEndpoint{node: node, projectID: projectID, deploymentID: deploymentID}, ok
}

func requireComputeExecutor(c *gin.Context, authenticated *model.OpenFlareNode) (*model.OpenFlareNode, bool) {
	// Capability changes can arrive on a different controller instance than the preparation call.
	current, err := LoadHeartbeatNode(db.WithPrimaryReads(c.Request.Context()), authenticated)
	if abortAgentError(c, err) {
		return nil, false
	}
	if current.IsQuarantined() {
		abortAgentError(c, newAgentError(http.StatusForbidden, errNodeQuarantined))
		return nil, false
	}
	if current.Engine != enginePingora || !current.HasCapability(protocol.ComputeExecutorCapability) ||
		(current.NodeType != nodeTypeEdge && current.NodeType != model.OpenFlareComputeNodeType) {
		response.AbortForbidden(c, "computeExecutorRequired")
		return nil, false
	}
	return current, true
}

func abortComputeOperation(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		response.AbortNotFound(c, "computeAssignmentNotFound")
	case errors.Is(err, repository.ErrComputeReportSuperseded):
		response.AbortConflict(c, "computeReportSuperseded")
	case errors.Is(err, repository.ErrComputeAttemptChanged):
		response.AbortConflict(c, "computeAttemptChanged")
	default:
		logger.ErrorF(c.Request.Context(), "compute agent operation %s: %v", c.FullPath(), err)
		response.AbortInternal(c, errAgentOperationFailed)
	}
}
