// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package nettools

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netquality"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	"github.com/google/uuid"
)

// DispatchPing validates parameters and dispatches batch Ping/TCPing/HTTP probes to edge nodes.
func DispatchPing(ctx context.Context, input PingDispatchInput) (*ProbeTaskState, error) {
	proto := strings.ToLower(strings.TrimSpace(input.Protocol))
	if proto == "" {
		proto = probeProtoICMP
	}
	if proto != probeProtoICMP && proto != probeProtoTCP && proto != probeProtoHTTP {
		return nil, newValidationError(errPingProtocolInvalid)
	}
	if input.Port != nil && (*input.Port == 0) {
		return nil, newValidationError(errInvalidPort)
	}
	target, _, err := ValidateProbeTarget(ctx, input.Target, proto == probeProtoHTTP, false)
	if err != nil {
		return nil, err
	}

	count := clampInt(input.Count, defaultPingCount, minPingCount, maxPingCount)
	intervalMs := clampInt(input.IntervalMs, defaultPingIntervalMs, minPingIntervalMs, maxPingIntervalMs)
	timeoutMsVal := clampInt(input.TimeoutMs, defaultPingTimeoutMs, minProbeTimeoutMs, maxProbeTimeoutMs)
	timeoutMs := uint64(timeoutMsVal) //nolint:gosec // clamped positive 500..10000

	nodes, err := selectDispatchNodes(ctx, input.NodeIDs)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	taskID := "ping-" + uuid.NewString()
	state := &ProbeTaskState{
		TaskID:     taskID,
		Kind:       "ping_batch",
		Target:     target,
		CreatedAt:  now,
		ExpiresAt:  now.Add(taskTTL),
		TotalNodes: len(nodes),
		Status:     TaskStatusRunning,
		Nodes:      make([]*ProbeNodeResult, 0, len(nodes)),
	}

	for _, n := range nodes {
		res := &ProbeNodeResult{
			NodeID:   n.NodeID,
			NodeName: n.Name,
			NodeGeo:  n.GeoName,
			NodeASN:  n.ASN,
			Status:   NodeResultStatusPending,
		}
		dispatch := protocol.NetProbeTaskDispatch{
			ProbeID: taskID,
			Kind:    "ping_batch",
			Ping: &protocol.PingBatchRequest{
				Protocol:   proto,
				Target:     target,
				Port:       input.Port,
				Count:      uint8(count),       //nolint:gosec // clamped 1..10
				IntervalMs: uint64(intervalMs), //nolint:gosec // clamped positive 100..2000
				TimeoutMs:  &timeoutMs,
			},
		}
		if !websocket.DispatchNetProbeTask(ctx, n.NodeID, dispatch) {
			res.Status = NodeResultStatusOffline
			res.Error = errNodeWSUnavailable
		}
		state.Nodes = append(state.Nodes, res)
	}
	saveTaskState(ctx, state)
	return state, nil
}

// DispatchTraceroute validates parameters and dispatches trippy-core traceroutes to edge nodes.
func DispatchTraceroute(ctx context.Context, input TracerouteDispatchInput) (*ProbeTaskState, error) {
	proto := strings.ToLower(strings.TrimSpace(input.Protocol))
	if proto == "" {
		proto = probeProtoICMP
	}
	if proto != probeProtoICMP && proto != probeProtoUDP && proto != probeProtoTCP {
		return nil, newValidationError(errTraceProtocolInvalid)
	}
	if input.Port != nil && (*input.Port == 0) {
		return nil, newValidationError(errInvalidPort)
	}
	target, hostOnly, err := ValidateProbeTarget(ctx, input.Target, false, false)
	if err != nil {
		return nil, err
	}
	_ = target

	maxHops := clampInt(input.MaxHops, defaultTraceMaxHops, minTraceMaxHops, maxTraceMaxHops)
	probesPerHop := clampInt(input.ProbesPerHop, defaultTraceProbes, minTraceProbes, maxTraceProbes)
	timeoutMsVal := clampInt(input.TimeoutMs, defaultTraceTimeoutMs, minProbeTimeoutMs, maxTraceTimeoutMs)
	timeoutMs := uint64(timeoutMsVal) //nolint:gosec // clamped positive 500..5000

	nodes, err := selectDispatchNodes(ctx, input.NodeIDs)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	taskID := "trace-" + uuid.NewString()
	state := &ProbeTaskState{
		TaskID:     taskID,
		Kind:       "traceroute",
		Target:     hostOnly,
		CreatedAt:  now,
		ExpiresAt:  now.Add(taskTTL),
		TotalNodes: len(nodes),
		Status:     TaskStatusRunning,
		Nodes:      make([]*ProbeNodeResult, 0, len(nodes)),
	}

	for _, n := range nodes {
		res := &ProbeNodeResult{
			NodeID:   n.NodeID,
			NodeName: n.Name,
			NodeGeo:  n.GeoName,
			NodeASN:  n.ASN,
			Status:   NodeResultStatusPending,
		}
		dispatch := protocol.NetProbeTaskDispatch{
			ProbeID: taskID,
			Kind:    "traceroute",
			Traceroute: &protocol.TracerouteRequest{
				Target:       hostOnly,
				Protocol:     proto,
				Port:         input.Port,
				MaxHops:      uint8(maxHops),      //nolint:gosec // clamped 1..40
				ProbesPerHop: uint8(probesPerHop), //nolint:gosec // clamped 1..5
				TimeoutMs:    &timeoutMs,
			},
		}
		if !websocket.DispatchNetProbeTask(ctx, n.NodeID, dispatch) {
			res.Status = NodeResultStatusOffline
			res.Error = errNodeWSUnavailable
		}
		state.Nodes = append(state.Nodes, res)
	}
	saveTaskState(ctx, state)
	return state, nil
}

// GetTask fetches the latest aggregated multi-node diagnostic task snapshot.
func GetTask(ctx context.Context, taskID string) (*ProbeTaskState, error) {
	return loadTaskState(ctx, taskID)
}

// ListTracerouteHistory returns paginated historical traceroute records with decoded hops and AS paths.
func ListTracerouteHistory(ctx context.Context, query TracerouteHistoryQuery) (*TracerouteHistoryPage, error) {
	rows, total, err := networkquality.ListOpenFlareTracerouteRecords(ctx, model.TracerouteRecordQuery{
		Page:        query.Page,
		PageSize:    query.PageSize,
		NodeID:      strings.TrimSpace(query.NodeID),
		Target:      strings.TrimSpace(query.Target),
		TriggerType: strings.TrimSpace(query.TriggerType),
		TargetASN:   query.TargetASN,
	})
	if err != nil {
		return nil, err
	}

	results := make([]TracerouteHistoryItem, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		var hops []netquality.EnrichedTracerouteHop
		_ = json.Unmarshal([]byte(r.HopsJSON), &hops)
		var asPath []uint32
		_ = json.Unmarshal([]byte(r.ASPathJSON), &asPath)
		results = append(results, TracerouteHistoryItem{
			ID:            r.ID,
			TaskID:        r.TaskID,
			TriggerType:   r.TriggerType,
			NodeID:        r.NodeID,
			Target:        r.Target,
			ResolvedIP:    r.ResolvedIP,
			TargetASN:     r.TargetASN,
			TargetCountry: r.TargetCountry,
			Protocol:      r.Protocol,
			HopCount:      r.HopCount,
			Reached:       r.Reached,
			TotalRTTMs:    r.TotalRTTMs,
			Hops:          hops,
			ASPath:        asPath,
			ErrorMessage:  r.ErrorMessage,
			CreatedAt:     r.CreatedAt,
		})
	}
	return &TracerouteHistoryPage{
		Total:   total,
		Results: results,
	}, nil
}

func selectDispatchNodes(ctx context.Context, requestedIDs []string) ([]cpnode.OpenFlareNode, error) {
	var candidates []cpnode.OpenFlareNode
	var err error
	cleanIDs := cleanNodeIDSlice(requestedIDs)
	if len(cleanIDs) > 0 {
		candidates, err = cpnode.ListNodesByNodeIDs(ctx, cleanIDs)
	} else {
		candidates, err = cpnode.ListNodes(ctx)
	}
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	selected := make([]cpnode.OpenFlareNode, 0, min(len(candidates), maxDispatchNodes))
	for i := range candidates {
		n := candidates[i]
		if n.IsQuarantined() {
			continue
		}
		if n.NodeType != "" && n.NodeType != edgeNodeType {
			continue
		}
		if len(cleanIDs) == 0 && n.Status != "online" && (n.LastSeenAt == nil || now.Sub(*n.LastSeenAt) > onlineNodeWindow) {
			continue
		}
		if settings.IsNetworkQualityEnabled(ctx) && n.ASN == 0 && strings.TrimSpace(n.IP) != "" {
			netintel.EnrichNodeASN(&n)
		}
		selected = append(selected, n)
		if len(selected) >= maxDispatchNodes {
			break
		}
	}
	if len(selected) == 0 {
		return nil, newValidationError(errNoEligibleNodes)
	}
	return selected, nil
}
