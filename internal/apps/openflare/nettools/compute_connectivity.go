// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nettools

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	computeConnectivityKind = "compute_connectivity"
	edgeNodeType            = "edge_node"
	maxComputeProbeSamples  = 6
)

// ComputeProbeInput selects an ingress Edge and a registered executor.
type ComputeProbeInput struct {
	EdgeID     uint `json:"edge_id" binding:"required"`
	ExecutorID uint `json:"executor_id" binding:"required"`
}

// DispatchComputeProbe starts an authenticated HEAD connectivity probe from an Edge node to a Compute executor.
func DispatchComputeProbe(ctx context.Context, input ComputeProbeInput) (*ProbeTaskState, error) {
	return dispatchComputeProbe(ctx, input)
}

func dispatchComputeProbe(ctx context.Context, input ComputeProbeInput) (*ProbeTaskState, error) {
	edge, err := cpnode.GetNodeByID(ctx, input.EdgeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, newNotFoundError("topologyNodeNotFound")
	}
	if err != nil {
		return nil, err
	}
	if (edge.NodeType != "" && edge.NodeType != edgeNodeType) || edge.IsQuarantined() {
		return nil, newValidationError("topologyEdgeRequired")
	}
	executor, err := cpnode.GetNodeByID(ctx, input.ExecutorID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, newNotFoundError("topologyNodeNotFound")
	}
	if err != nil {
		return nil, err
	}
	if executor.NodeType != cpnode.OpenFlareComputeNodeType || executor.IsQuarantined() {
		return nil, newValidationError("topologyComputeRequired")
	}
	edgeCtx := cpnode.EdgeRoutingContext{
		ID:                    edge.ID,
		NodeID:                edge.NodeID,
		OwnerUserID:           edge.OwnerUserID,
		HostFingerprint:       edge.HostFingerprint,
		OFCPeerPort:           edge.OFCPeerPort,
		HasComputeEdgeIngress: edge.HasCapability(protocol.ComputeEdgeIngressCapability),
		HasEdgeMeshCompute:    edge.HasCapability(protocol.EdgeMeshComputeCapability),
	}
	execEndpoint := cpnode.ProbeEndpoint{
		ID:              executor.ID,
		OwnerUserID:     executor.OwnerUserID,
		HostFingerprint: executor.HostFingerprint,
		InvokeSocket:    executor.ComputeInvokeSocket,
		SigningKey:      cpnode.DirectComputeSigningKeyForToken(executor.AccessToken),
	}
	probe, err := publication.BuildComputeConnectivityProbe(ctx, edgeCtx, execEndpoint)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	result := &ProbeNodeResult{NodeID: edge.NodeID, NodeName: edge.Name, Status: NodeResultStatusPending}
	state := &ProbeTaskState{
		TaskID: "compute-" + uuid.NewString(), Kind: computeConnectivityKind, Target: executor.Name,
		ExecutorID: executor.ID, CreatedAt: now, ExpiresAt: now.Add(taskTTL), Nodes: []*ProbeNodeResult{result},
	}
	if len(probe.Paths) == 0 {
		result.Status = NodeResultStatusFailed
		result.Error = "noCandidatePaths"
		result.Compute = []protocol.ComputeConnectivitySample{{
			Outcome:        cpobs.ComputeDiagnosticNoCandidatePaths,
			DiagnosticCode: cpobs.ComputeDiagnosticNoCandidatePaths,
		}}
		result.FinishedAt = now.Format(time.RFC3339)
		recomputeTaskCounters(state, now)
		saveTaskState(ctx, state)
		return state, nil
	}
	recomputeTaskCounters(state, now)
	saveTaskState(ctx, state)
	if !websocket.DispatchNetProbeTask(ctx, edge.NodeID, protocol.NetProbeTaskDispatch{
		ProbeID: state.TaskID, Kind: computeConnectivityKind, Compute: probe,
	}) {
		result.Status = NodeResultStatusOffline
		result.Error = errNodeWSUnavailable
		saveTaskState(ctx, state)
	}
	return state, nil
}

// DispatchComputeProbeHandler starts an authenticated HEAD probe from an Edge.
// @Summary 诊断 Edge 到 Compute 的调用路径
// @Tags openflare-network-tools
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param body body nettools.ComputeProbeInput true "入口 Edge 和计算实例"
// @Success 200 {object} response.Any{data=nettools.ProbeTaskState}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/network-tools/compute-probes [post]
func DispatchComputeProbeHandler(c *gin.Context) {
	var input ComputeProbeInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	state, err := dispatchComputeProbe(c.Request.Context(), input)
	if abortNetToolsError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(state))
}
