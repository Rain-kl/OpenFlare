// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"errors"
	"testing"
	"time"

	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestObservabilityAlertEvaluatorStateTransitions(t *testing.T) {
	ctx := context.Background()
	var emitted []cpinbox.Message
	var failPublish bool
	evaluator := newObsAlertEvaluator(func(_ context.Context, msg cpinbox.Message) error {
		if failPublish {
			return errors.New("db unavailable")
		}
		emitted = append(emitted, msg)
		return nil
	})

	nodeA := cpnode.OpenFlareNode{ID: 42, NodeID: "edge-nrt-02", Name: "NRT-02", Status: nodeStatusOnline, NodeType: cpnode.OpenFlareEdgeNodeType}
	online := onlineSetWithSources{
		online:     map[string]struct{}{nodeA.NodeID: {}},
		cpuCoresOK: true,
		accessOK:   true,
	}
	t0 := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)

	// 1. CPU warning (P2) and load warning (P2) emitted independently.
	snaps := map[string]*model.OpenFlareMetricSnapshot{
		nodeA.NodeID: {CPUUsagePercent: 78.5, Load5: 4.8},
	}
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, nil, online, t0)
	require.Len(t, emitted, 2)
	for _, m := range emitted {
		assert.Equal(t, cpinbox.P2, m.Priority)
		assert.Equal(t, "/nodes/detail?id=42", m.Link)
	}

	// 2. Unchanged severity is suppressed.
	emitted = nil
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, nil, online, t0.Add(time.Minute))
	assert.Empty(t, emitted)

	// 3. Transient cpuCores failure must NOT falsely recover load alert.
	noCores := online
	noCores.cpuCoresOK = false
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{}, nil, noCores, t0.Add(2*time.Minute))
	assert.Empty(t, emitted)

	// 4. Missing snapshot temporarily must NOT falsely recover cpu or load alerts.
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, map[string]*model.OpenFlareMetricSnapshot{}, map[string]int{nodeA.NodeID: 4}, nil, online, t0.Add(3*time.Minute))
	assert.Empty(t, emitted)

	// 5. Publish failure leaves state uncommitted so next tick retries escalation.
	snaps[nodeA.NodeID] = &model.OpenFlareMetricSnapshot{CPUUsagePercent: 94.2, Load5: 4.8}
	failPublish = true
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, nil, online, t0.Add(4*time.Minute))
	assert.Empty(t, emitted)

	failPublish = false
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, nil, online, t0.Add(5*time.Minute))
	require.Len(t, emitted, 1)
	assert.Equal(t, cpinbox.P1, emitted[0].Priority)
	assert.Contains(t, emitted[0].Content, "94.2%")

	// 6. critical -> warning hysteresis suppresses downgrade alert.
	emitted = nil
	snaps[nodeA.NodeID] = &model.OpenFlareMetricSnapshot{CPUUsagePercent: 80.0, Load5: 4.8}
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, nil, online, t0.Add(6*time.Minute))
	assert.Empty(t, emitted)

	// 7. Memory, storage, and latency alerts fire properly; error_rate recovery wording says "above the SLO threshold".
	snaps[nodeA.NodeID] = &model.OpenFlareMetricSnapshot{
		CPUUsagePercent:   30.0,
		MemoryUsedBytes:   800,
		MemoryTotalBytes:  1000,
		StorageUsedBytes:  920,
		StorageTotalBytes: 1000,
		Load5:             1.2,
	}
	highErrAndLatency := map[string]*fleetAccessAcc{
		nodeA.NodeID: {req: 100, s5xx: 5, rttCount: 50, rttSum: 50 * 300_000},
	}
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, highErrAndLatency, online, t0.Add(7*time.Minute))
	require.Len(t, emitted, 6) // cpu recovered, load recovered, memory warn, storage crit, error_rate crit, latency warn

	// Transient access query failure must NOT falsely recover error_rate or latency.
	emitted = nil
	noAccess := online
	noAccess.accessOK = false
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, nil, noAccess, t0.Add(8*time.Minute))
	assert.Empty(t, emitted)

	// Healthy access recovery emits P3 with accurate "above the SLO threshold" wording.
	healthyAccess := map[string]*fleetAccessAcc{
		nodeA.NodeID: {req: 100, s5xx: 0, rttCount: 50, rttSum: 50 * 20_000},
	}
	evaluator.reconcileNodes(ctx, []cpnode.OpenFlareNode{nodeA}, snaps, map[string]int{nodeA.NodeID: 4}, healthyAccess, online, t0.Add(9*time.Minute))
	var sawErrorRateRecovery bool
	for _, m := range emitted {
		if m.Priority == cpinbox.P3 && m.Title == "Request success rate recovered: NRT-02" {
			assert.Contains(t, m.Content, "returned above the SLO threshold")
			sawErrorRateRecovery = true
		}
	}
	assert.True(t, sawErrorRateRecovery)

	// 8. Node going offline prunes active alerts without emitting false P3 recoveries.
	emitted = nil
	offline := onlineSetWithSources{online: map[string]struct{}{}, cpuCoresOK: true, accessOK: true}
	evaluator.reconcileNodes(ctx, nil, snaps, map[string]int{}, nil, offline, t0.Add(10*time.Minute))
	assert.Empty(t, emitted)
	evaluator.mu.Lock()
	assert.Empty(t, evaluator.active)
	evaluator.mu.Unlock()
}
