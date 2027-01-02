// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	inboxSourceNodeObservability = "node_observability"
	obsAlertEvalInterval         = 60 * time.Second
	obsLoadWarningPerCore        = 1.0
	obsLoadCriticalPerCore       = 1.5

	obsMetricCPU       = "cpu"
	obsMetricMemory    = "memory"
	obsMetricStorage   = "storage"
	obsMetricLoad      = "load"
	obsMetricErrorRate = "error_rate"
	obsMetricLatency   = "latency"
)

type obsAlertKey struct {
	nodeID string
	metric string
}

type obsAlertState struct {
	severity  string // "warning" | "critical"
	episodeID uint64
}

type obsEvalAvailability struct {
	snapshotOK bool
	cpuCoresOK bool
	accessOK   bool
}

type obsFinding struct {
	metric   string
	severity string
	title    string
	content  string
}

type obsPlannedTransition struct {
	key        obsAlertKey
	isRecovery bool
	nextState  obsAlertState
	msg        cpinbox.Message
}

type obsAlertEvaluator struct {
	mu      sync.Mutex
	active  map[obsAlertKey]obsAlertState
	publish func(context.Context, cpinbox.Message) error
}

func newObsAlertEvaluator(publish func(context.Context, cpinbox.Message) error) *obsAlertEvaluator {
	if publish == nil {
		publish = func(ctx context.Context, msg cpinbox.Message) error {
			_, err := cpinbox.Publish(ctx, msg)
			return err
		}
	}
	return &obsAlertEvaluator{
		active:  make(map[obsAlertKey]obsAlertState),
		publish: publish,
	}
}

// StartObservabilityAlertMonitor periodically evaluates online edge node health and emits deduplicated inbox alerts.
func StartObservabilityAlertMonitor(ctx context.Context) lifecycle.ShutdownFunc {
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	evaluator := newObsAlertEvaluator(nil)

	go func() {
		defer close(done)
		ticker := time.NewTicker(obsAlertEvalInterval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if err := evaluator.evaluateOnce(loopCtx, time.Now().UTC()); err != nil && loopCtx.Err() == nil {
					logger.ErrorF(loopCtx, "[ObservabilityAlerts] evaluation failed: %v", err)
				}
			}
		}
	}()

	return func(shutdownCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-shutdownCtx.Done():
			return shutdownCtx.Err()
		}
	}
}

func (e *obsAlertEvaluator) evaluateOnce(ctx context.Context, now time.Time) error {
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return err
	}

	onlineNodes := make([]cpnode.OpenFlareNode, 0, len(nodes))
	nodeIDs := make([]string, 0, len(nodes))
	nodeIDSet := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if n.NodeType != "" && n.NodeType != cpnode.OpenFlareEdgeNodeType {
			continue
		}
		if computeNodeStatusAt(&n, now) != nodeStatusOnline {
			continue
		}
		onlineNodes = append(onlineNodes, n)
		nodeIDs = append(nodeIDs, n.NodeID)
		nodeIDSet[n.NodeID] = struct{}{}
	}

	if len(onlineNodes) == 0 {
		e.pruneAbsent(nodeIDSet)
		return nil
	}

	latestRows, err := cpobs.ListLatestMetricSnapshotsSince(ctx, "", now.Add(-fleetLatestMetricLookback))
	if err != nil {
		return err
	}
	latestSnapshots := observability.LatestMetricSnapshotsByNode(latestRows)

	cpuCoresOK := true
	cpuCoresByNode, err := cpnode.ListCPUCores(ctx, nodeIDs)
	if err != nil {
		cpuCoresOK = false
		cpuCoresByNode = map[string]int{}
		logger.WarnF(ctx, "[ObservabilityAlerts] failed to load CPU cores; skipping load recovery evaluation: %v", err)
	}

	accessOK := true
	recentAccessRows, err := cpobs.NodePerformanceBuckets(ctx, model.OpenFlareAccessLogQuery{
		Since: now.Add(-fleetHealthLookback),
		Until: now,
	}, int64(fleetHealthLookback.Seconds()))
	if err != nil {
		accessOK = false
		recentAccessRows = nil
		logger.WarnF(ctx, "[ObservabilityAlerts] failed to load access performance buckets; skipping access recovery evaluation: %v", err)
	}
	recentHealthByNode := indexRecentHealthByNode(recentAccessRows, nodeIDSet)

	e.reconcileNodes(ctx, onlineNodes, latestSnapshots, cpuCoresByNode, recentHealthByNode, onlineSetWithSources{
		online:     nodeIDSet,
		cpuCoresOK: cpuCoresOK,
		accessOK:   accessOK,
	}, now)
	return nil
}

type onlineSetWithSources struct {
	online     map[string]struct{}
	cpuCoresOK bool
	accessOK   bool
}

func (e *obsAlertEvaluator) pruneAbsent(onlineSet map[string]struct{}) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for k := range e.active {
		if _, ok := onlineSet[k.nodeID]; !ok {
			delete(e.active, k)
		}
	}
}

func (e *obsAlertEvaluator) reconcileNodes(
	ctx context.Context,
	onlineNodes []cpnode.OpenFlareNode,
	snapshots map[string]*model.OpenFlareMetricSnapshot,
	cpuCores map[string]int,
	healthByNode map[string]*fleetAccessAcc,
	state onlineSetWithSources,
	now time.Time,
) {
	e.pruneAbsent(state.online)
	for _, n := range onlineNodes {
		snap := snapshots[n.NodeID]
		cores := cpuCores[n.NodeID]
		avail := obsEvalAvailability{
			snapshotOK: snap != nil,
			cpuCoresOK: state.cpuCoresOK && cores > 0,
			accessOK:   state.accessOK,
		}
		findings := evaluateNodeFindings(&n, snap, cores, healthByNode[n.NodeID])
		e.applyNodeFindings(ctx, &n, findings, avail, now)
	}
}

func canConfirmRecovery(metric string, avail obsEvalAvailability) bool {
	switch metric {
	case obsMetricCPU, obsMetricMemory, obsMetricStorage:
		return avail.snapshotOK
	case obsMetricLoad:
		return avail.snapshotOK && avail.cpuCoresOK
	case obsMetricErrorRate, obsMetricLatency:
		return avail.accessOK
	default:
		return avail.snapshotOK
	}
}

func (e *obsAlertEvaluator) applyNodeFindings(
	ctx context.Context,
	n *cpnode.OpenFlareNode,
	findings map[string]obsFinding,
	avail obsEvalAvailability,
	now time.Time,
) {
	link, linkText := "/nodes/observability", "View node observability"
	if n.ID > 0 {
		link = fmt.Sprintf("/nodes/detail?id=%d", n.ID)
		linkText = "View node details"
	}
	label := n.Name
	if label == "" {
		label = n.NodeID
	}

	var planned []obsPlannedTransition
	e.mu.Lock()
	for key, prev := range e.active {
		if key.nodeID != n.NodeID {
			continue
		}
		if _, stillActive := findings[key.metric]; stillActive {
			continue
		}
		if !canConfirmRecovery(key.metric, avail) {
			continue
		}
		planned = append(planned, obsPlannedTransition{
			key:        key,
			isRecovery: true,
			msg: cpinbox.Message{
				EventID:  fmt.Sprintf("obs:%s:%s:recovered:%d", n.NodeID, key.metric, prev.episodeID),
				Source:   inboxSourceNodeObservability,
				Priority: cpinbox.P3,
				Title:    fmt.Sprintf("%s recovered: %s", metricDisplayName(key.metric), label),
				Content:  recoveryContent(key.metric, label),
				Link:     link,
				LinkText: linkText,
			},
		})
	}

	for metric, finding := range findings {
		key := obsAlertKey{nodeID: n.NodeID, metric: metric}
		prev, exists := e.active[key]
		if exists && (prev.severity == finding.severity || (prev.severity == fleetHealthCritical && finding.severity == fleetHealthWarning)) {
			continue
		}
		// episodeID is scoped to this in-memory process evaluator; multi-replica API
		// deployments require a shared leader or store if cross-replica dedup is needed.
		episodeID := uint64(now.UnixNano())
		if exists && episodeID <= prev.episodeID {
			episodeID = prev.episodeID + 1
		}
		prio := cpinbox.P2
		if finding.severity == fleetHealthCritical {
			prio = cpinbox.P1
		}
		planned = append(planned, obsPlannedTransition{
			key:        key,
			isRecovery: false,
			nextState:  obsAlertState{severity: finding.severity, episodeID: episodeID},
			msg: cpinbox.Message{
				EventID:  fmt.Sprintf("obs:%s:%s:%s:%d", n.NodeID, metric, finding.severity, episodeID),
				Source:   inboxSourceNodeObservability,
				Priority: prio,
				Title:    finding.title,
				Content:  finding.content,
				Link:     link,
				LinkText: linkText,
			},
		})
	}
	e.mu.Unlock()

	for _, tr := range planned {
		if err := e.publish(context.WithoutCancel(ctx), tr.msg); err != nil {
			logger.ErrorF(ctx, "[ObservabilityAlerts] publish failed for %s/%s (will retry next tick): %v", n.NodeID, tr.msg.EventID, err)
			continue
		}
		e.mu.Lock()
		if tr.isRecovery {
			delete(e.active, tr.key)
		} else {
			e.active[tr.key] = tr.nextState
		}
		e.mu.Unlock()
	}
}

func recoveryContent(metric, label string) string {
	if metric == obsMetricErrorRate {
		return fmt.Sprintf("Request success rate on node %s returned above the SLO threshold.", label)
	}
	return fmt.Sprintf("%s on node %s returned within normal thresholds.", metricDisplayName(metric), label)
}

func evaluateNodeFindings(
	n *cpnode.OpenFlareNode,
	snap *model.OpenFlareMetricSnapshot,
	cpuCores int,
	healthAcc *fleetAccessAcc,
) map[string]obsFinding {
	findings := make(map[string]obsFinding)
	label := n.Name
	if label == "" {
		label = n.NodeID
	}

	evalSnapshotFindings(findings, label, snap, cpuCores)
	evalAccessFindings(findings, label, healthAcc)
	return findings
}

func evalSnapshotFindings(findings map[string]obsFinding, label string, snap *model.OpenFlareMetricSnapshot, cpuCores int) {
	if snap == nil {
		return
	}
	evalPercentResource(findings, obsMetricCPU, label, snap.CPUUsagePercent)
	if snap.MemoryTotalBytes > 0 {
		memPct := (float64(snap.MemoryUsedBytes) / float64(snap.MemoryTotalBytes)) * percentFactor
		evalPercentResource(findings, obsMetricMemory, label, memPct)
	}
	if snap.StorageTotalBytes > 0 {
		diskPct := (float64(snap.StorageUsedBytes) / float64(snap.StorageTotalBytes)) * percentFactor
		evalPercentResource(findings, obsMetricStorage, label, diskPct)
	}
	if cpuCores <= 0 || snap.Load5 <= 0 {
		return
	}
	perCore := snap.Load5 / float64(cpuCores)
	switch {
	case perCore >= obsLoadCriticalPerCore:
		findings[obsMetricLoad] = obsFinding{
			metric:   obsMetricLoad,
			severity: fleetHealthCritical,
			title:    fmt.Sprintf("System load critical: %s", label),
			content:  fmt.Sprintf("The 5-minute load average on node %s reached %.2f (%d logical cores, %.2f per core), exceeding the critical threshold of %.2f.\n\nCheck CPU contention and blocked processes on this node.", label, snap.Load5, cpuCores, perCore, obsLoadCriticalPerCore),
		}
	case perCore >= obsLoadWarningPerCore:
		findings[obsMetricLoad] = obsFinding{
			metric:   obsMetricLoad,
			severity: fleetHealthWarning,
			title:    fmt.Sprintf("System load elevated: %s", label),
			content:  fmt.Sprintf("The 5-minute load average on node %s reached %.2f (%d logical cores, %.2f per core), exceeding the warning threshold of %.2f.\n\nMonitor concurrent workload on this node.", label, snap.Load5, cpuCores, perCore, obsLoadWarningPerCore),
		}
	}
}

func evalAccessFindings(findings map[string]obsFinding, label string, healthAcc *fleetAccessAcc) {
	if healthAcc == nil {
		return
	}
	successRate, edgeRTT, originRTT := computeAccessAverages(healthAcc)
	if healthAcc.req >= fleetMinRequestsForRate && successRate != nil {
		switch {
		case *successRate < fleetSuccessRateCritPct:
			findings[obsMetricErrorRate] = obsFinding{
				metric:   obsMetricErrorRate,
				severity: fleetHealthCritical,
				title:    fmt.Sprintf("Request success rate critical: %s", label),
				content:  fmt.Sprintf("Non-5xx success rate on node %s over the last hour dropped to %.2f%% (%d requests), below the critical threshold of %.1f%%.\n\nInspect upstream health and edge error logs.", label, *successRate, healthAcc.req, fleetSuccessRateCritPct),
			}
		case *successRate < fleetSuccessRateSLOPct:
			findings[obsMetricErrorRate] = obsFinding{
				metric:   obsMetricErrorRate,
				severity: fleetHealthWarning,
				title:    fmt.Sprintf("Request success rate below SLO: %s", label),
				content:  fmt.Sprintf("Non-5xx success rate on node %s over the last hour is %.2f%% (%d requests), below the target SLO of %.1f%%.", label, *successRate, healthAcc.req, fleetSuccessRateSLOPct),
			}
		}
	}
	switch {
	case fleetLatencyHigh(edgeRTT, healthAcc.rttCount):
		findings[obsMetricLatency] = obsFinding{
			metric:   obsMetricLatency,
			severity: fleetHealthWarning,
			title:    fmt.Sprintf("Edge network latency elevated: %s", label),
			content:  fmt.Sprintf("Average client-to-edge TCP RTT on node %s over the last hour is %.0f ms (%d samples), exceeding the warning threshold of %.0f ms.", label, *edgeRTT, healthAcc.rttCount, fleetLatencyWarnMs),
		}
	case fleetLatencyHigh(originRTT, healthAcc.originRTTCount):
		findings[obsMetricLatency] = obsFinding{
			metric:   obsMetricLatency,
			severity: fleetHealthWarning,
			title:    fmt.Sprintf("Origin latency elevated: %s", label),
			content:  fmt.Sprintf("Average origin TCP RTT on node %s over the last hour is %.0f ms (%d samples), exceeding the warning threshold of %.0f ms.", label, *originRTT, healthAcc.originRTTCount, fleetLatencyWarnMs),
		}
	}
}

func evalPercentResource(findings map[string]obsFinding, metric, label string, pct float64) {
	if pct >= fleetResourceCriticalPct {
		findings[metric] = obsFinding{
			metric:   metric,
			severity: fleetHealthCritical,
			title:    fmt.Sprintf("%s critical: %s", metricDisplayName(metric), label),
			content:  fmt.Sprintf("%s on node %s reached %.1f%%, exceeding the %.0f%% critical threshold.\n\nInspect request volume and process resource usage on this node.", metricDisplayName(metric), label, pct, fleetResourceCriticalPct),
		}
	} else if pct >= fleetResourceWarningPct {
		findings[metric] = obsFinding{
			metric:   metric,
			severity: fleetHealthWarning,
			title:    fmt.Sprintf("%s elevated: %s", metricDisplayName(metric), label),
			content:  fmt.Sprintf("%s on node %s reached %.1f%%, exceeding the %.0f%% warning threshold.", metricDisplayName(metric), label, pct, fleetResourceWarningPct),
		}
	}
}

func metricDisplayName(metric string) string {
	switch metric {
	case obsMetricCPU:
		return "CPU usage"
	case obsMetricMemory:
		return "Memory usage"
	case obsMetricStorage:
		return "Storage usage"
	case obsMetricLoad:
		return "System load"
	case obsMetricErrorRate:
		return "Request success rate"
	case obsMetricLatency:
		return "Network latency"
	default:
		return metric
	}
}
