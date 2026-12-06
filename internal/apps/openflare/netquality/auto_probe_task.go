// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"github.com/google/uuid"
)

const (
	// NetQualityProbeTask is the Asynq task name for periodic automated edge active probes.
	NetQualityProbeTask = "openflare:netquality_probe"
	// TaskTypeNetQualityProbe is the admin task type for automated network quality probing.
	TaskTypeNetQualityProbe = "of_netquality_probe"

	autoProbeIDPrefix               = "auto-"
	autoProbeGlobalDispatchBudget   = 24
	autoProbeMaxTargetsPerNode      = 4
	autoProbeMaxNodesPerTarget      = 4
	autoProbeMaxPacketCostPerNode   = 120
	autoProbeTraceroutePacketCost   = 48
	autoProbePingPacketCost         = 4
	autoProbeTimeoutMs              = uint64(1500)
	autoProbePingCount              = uint8(4)
	autoProbePingIntervalMs         = uint64(200)
	autoProbeMaxHops                = uint8(24)
	autoProbeProbesPerHop           = uint8(2)
	autoProbeBackoffBase            = 15 * time.Minute
	autoProbeBackoffMax             = 24 * time.Hour
	autoProbeMinCooldown            = 20 * time.Minute
	autoProbeFreshSkipAge           = 2 * time.Hour
	autoProbeFreshMinConfidence     = 0.85
	autoProbeExploreStaleAge        = 6 * time.Hour
	autoProbeExploreBonus           = 1.35
	autoProbeNeverProbedStaleFactor = 2.0
	autoProbeStaleBaseFactor        = 0.5
	autoProbeStaleHalfHours         = 12.0
	autoProbeMinUncertainty         = 0.15
	autoProbeDispersionScaleMs      = 50.0
	autoProbeMaxUncertainty         = 2.5
	autoProbeOptimalConfFloor       = 0.72
	percentDivisor                  = 100.0
	maxTrackedAutoProbeIDs          = 2048
)

type autoProbeTargetMeta struct {
	targetID      uint
	anycastStatus string
	port          int
}

var (
	autoProbeMetaMu          sync.Mutex
	autoProbeDispatchTargets = make(map[string]autoProbeTargetMeta)
	dispatchNetProbeFn       = websocket.DispatchNetProbeTask
)

func recordAutoProbeMeta(probeID string, meta autoProbeTargetMeta) {
	autoProbeMetaMu.Lock()
	defer autoProbeMetaMu.Unlock()
	if len(autoProbeDispatchTargets) >= maxTrackedAutoProbeIDs {
		autoProbeDispatchTargets = make(map[string]autoProbeTargetMeta)
	}
	autoProbeDispatchTargets[probeID] = meta
}

func consumeAutoProbeMeta(probeID string) (autoProbeTargetMeta, bool) {
	autoProbeMetaMu.Lock()
	defer autoProbeMetaMu.Unlock()
	meta, ok := autoProbeDispatchTargets[probeID]
	if ok {
		delete(autoProbeDispatchTargets, probeID)
	}
	return meta, ok
}

func resetAutoProbeTracking() {
	autoProbeMetaMu.Lock()
	autoProbeDispatchTargets = make(map[string]autoProbeTargetMeta)
	autoProbeMetaMu.Unlock()
}

// NetQualityProbeMeta describes the background auto-probe task in the admin task catalog.
var NetQualityProbeMeta = task.TaskMeta{
	Type:         TaskTypeNetQualityProbe,
	AsynqTask:    NetQualityProbeTask,
	Name:         "OpenFlare automated network quality probe",
	Description:  "Dispatch rate-limited active probes to managed probe targets using traffic heat, prediction uncertainty, staleness, and non-optimal exploration",
	SupportsTime: false,
	MaxRetry:     task.DefaultMaxRetry,
	Queue:        task.QueueDefault,
	Retryable:    true,
}

// ProbeHandler executes periodic automated edge active probes.
type ProbeHandler struct{}

// Execute runs one auto-probe dispatch pass.
func (h *ProbeHandler) Execute(ctx context.Context, _ []byte) (*task.TaskResult, error) {
	task.AppendLog(ctx, "Starting automated network quality probe dispatch")
	summary, err := RunAutoProbe(ctx)
	if err != nil {
		task.AppendLog(ctx, "Automated network quality probe failed: %v", err)
		return nil, err
	}
	detailBytes, _ := json.Marshal(summary)
	msg := fmt.Sprintf(
		"Automated probe finished: enabled=%t online_nodes=%d targets=%d dispatched=%d skipped_backoff=%d",
		summary.Enabled,
		summary.OnlineNodes,
		summary.TargetsUsed,
		summary.Dispatched,
		summary.SkippedBackoff,
	)
	task.AppendLog(ctx, "%s", msg)
	return &task.TaskResult{
		Message: msg,
		Detail:  string(detailBytes),
	}, nil
}

// AutoProbeSummary summarizes one automated probe dispatch run.
type AutoProbeSummary struct {
	Enabled        bool `json:"enabled"`
	OnlineNodes    int  `json:"online_nodes"`
	TargetsUsed    int  `json:"targets_used"`
	Dispatched     int  `json:"dispatched"`
	SkippedBackoff int  `json:"skipped_backoff"`
	PacketBudget   int  `json:"packet_budget_used"`
}

type probeStateKey struct {
	nodeID   string
	targetID uint
}

type probeHeatKey struct {
	asn     uint32
	country string
	region  string
}

type probeScheduleCandidate struct {
	node       cpnode.OpenFlareNode
	target     *networkquality.OpenFlareProbeTarget
	score      float64
	packetCost int
}

// RunAutoProbe dispatches budget-bounded active probes against managed of_probe_targets using
// traffic heat, prediction uncertainty, staleness, and non-optimal node exploration.
func RunAutoProbe(ctx context.Context) (*AutoProbeSummary, error) {
	if !db.Available(ctx) {
		return nil, fmt.Errorf("database not initialized")
	}
	if !settings.IsNetworkQualityEnabled(ctx) {
		return &AutoProbeSummary{Enabled: false}, nil
	}
	cfg, cfgErr := settings.GetSystemConfigByKey(ctx, model.ConfigKeyNetIntelAutoProbeEnabled)
	if cfgErr == nil && strings.EqualFold(strings.TrimSpace(cfg.Value), "false") {
		return &AutoProbeSummary{Enabled: false}, nil
	}

	now := time.Now().UTC()
	onlineNodes, err := listOnlineEdgeNodes(ctx, now)
	if err != nil {
		return nil, err
	}
	if len(onlineNodes) == 0 {
		return &AutoProbeSummary{Enabled: true}, nil
	}

	targets, err := networkquality.ListEnabledOpenFlareProbeTargets(ctx)
	if err != nil {
		return nil, fmt.Errorf("list enabled probe targets: %w", err)
	}
	if len(targets) == 0 {
		return &AutoProbeSummary{
			Enabled:     true,
			OnlineNodes: len(onlineNodes),
		}, nil
	}

	candidates, skippedBackoff := buildProbeScheduleCandidates(ctx, now, onlineNodes, targets)
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].node.NodeID != candidates[j].node.NodeID {
			return candidates[i].node.NodeID < candidates[j].node.NodeID
		}
		return candidates[i].target.ID < candidates[j].target.ID
	})

	dispatched, usedTargets, usedPackets := dispatchBudgetedCandidates(ctx, now, candidates)
	return &AutoProbeSummary{
		Enabled:        true,
		OnlineNodes:    len(onlineNodes),
		TargetsUsed:    usedTargets,
		Dispatched:     dispatched,
		SkippedBackoff: skippedBackoff,
		PacketBudget:   usedPackets,
	}, nil
}

func listOnlineEdgeNodes(ctx context.Context, now time.Time) ([]cpnode.OpenFlareNode, error) {
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	online := make([]cpnode.OpenFlareNode, 0, len(nodes))
	for i := range nodes {
		n := nodes[i]
		if n.IsQuarantined() {
			continue
		}
		if n.NodeType != "" && n.NodeType != "edge_node" {
			continue
		}
		if n.Status == "online" || (n.LastSeenAt != nil && now.Sub(*n.LastSeenAt) <= onlineWindow) {
			online = append(online, n)
		}
	}
	return online, nil
}

func buildProbeScheduleCandidates(
	ctx context.Context,
	now time.Time,
	onlineNodes []cpnode.OpenFlareNode,
	targets []*networkquality.OpenFlareProbeTarget,
) ([]probeScheduleCandidate, int) {
	targetIDs := make([]uint, 0, len(targets))
	for _, t := range targets {
		if t != nil && t.ID > 0 {
			targetIDs = append(targetIDs, t.ID)
		}
	}
	states, _ := networkquality.ListOpenFlareProbeTargetStates(ctx, "", targetIDs)
	stateMap := make(map[probeStateKey]*networkquality.OpenFlareProbeTargetState, len(states))
	for _, st := range states {
		if st != nil {
			stateMap[probeStateKey{nodeID: st.NodeID, targetID: st.TargetID}] = st
		}
	}

	measured, _ := networkquality.ListOpenFlareNetworkQualityMatrixMeasured(ctx)
	heatMap := buildTrafficHeatMap(measured)
	predictor, _ := LoadLivePredictor(ctx)
	if predictor == nil {
		predictor = NewPredictor(now, onlineNodes, measured, nil, currentErrorCalibration())
	}

	var candidates []probeScheduleCandidate
	skippedBackoff := 0
	for _, target := range targets {
		if target == nil || !target.Enabled || strings.TrimSpace(target.IP) == "" {
			continue
		}
		optimalNodeID, predsByNode := evaluateTargetNodesPrediction(predictor, onlineNodes, target)
		heat := lookupTargetTrafficHeat(heatMap, target)
		pktCost := probePacketCost(target.ProbeProto)
		for _, node := range onlineNodes {
			st := stateMap[probeStateKey{nodeID: node.NodeID, targetID: target.ID}]
			if isProbeStateBlocked(now, st) {
				skippedBackoff++
				continue
			}
			pred := predsByNode[node.NodeID]
			if isProbeMeasurementFresh(now, st, pred) {
				continue
			}
			score := scoreProbeCandidate(now, heat, node.NodeID == optimalNodeID, st, pred)
			candidates = append(candidates, probeScheduleCandidate{
				node:       node,
				target:     target,
				score:      score,
				packetCost: pktCost,
			})
		}
	}
	return candidates, skippedBackoff
}

func buildTrafficHeatMap(rows []*networkquality.OpenFlareNetworkQualityMatrix) map[probeHeatKey]int {
	heat := make(map[probeHeatKey]int, len(rows))
	for _, r := range rows {
		if r == nil || r.ClientASN == 0 || r.TCPSampleCount <= 0 {
			continue
		}
		country := strings.ToUpper(strings.TrimSpace(r.ClientCountry))
		region := strings.ToUpper(strings.TrimSpace(r.ClientRegion))
		if region != "" {
			heat[probeHeatKey{asn: r.ClientASN, country: country, region: region}] += r.TCPSampleCount
		}
		if country != "" {
			heat[probeHeatKey{asn: r.ClientASN, country: country}] += r.TCPSampleCount
		}
		heat[probeHeatKey{asn: r.ClientASN}] += r.TCPSampleCount
	}
	return heat
}

func lookupTargetTrafficHeat(heat map[probeHeatKey]int, t *networkquality.OpenFlareProbeTarget) float64 {
	if t == nil || t.ASN == 0 {
		return 1.0
	}
	country := strings.ToUpper(strings.TrimSpace(t.Country))
	region := pkgnetintel.NormalizeMatrixRegion(country, t.Region)
	samples := 0
	if region != "" {
		samples = heat[probeHeatKey{asn: t.ASN, country: country, region: region}]
	}
	if samples == 0 && country != "" {
		samples = heat[probeHeatKey{asn: t.ASN, country: country}]
	}
	if samples == 0 {
		samples = heat[probeHeatKey{asn: t.ASN}]
	}
	return 1.0 + math.Log1p(float64(max(0, samples)))
}

func evaluateTargetNodesPrediction(
	predictor *Predictor,
	nodes []cpnode.OpenFlareNode,
	t *networkquality.OpenFlareProbeTarget,
) (string, map[string]PredictionResult) {
	preds := make(map[string]PredictionResult, len(nodes))
	bestNode := ""
	bestScore := math.Inf(-1)
	country := strings.ToUpper(strings.TrimSpace(t.Country))
	region := pkgnetintel.NormalizeMatrixRegion(country, t.Region)
	ipFam := strings.ToLower(strings.TrimSpace(t.IPFamily))
	if ipFam == "" {
		ipFam = pkgnetintel.DetectIPFamily(t.IP)
	}
	for _, n := range nodes {
		res := predictor.Predict(PredictQuery{
			NodeID:        n.NodeID,
			ClientASN:     t.ASN,
			ClientCountry: country,
			ClientRegion:  region,
			IPFamily:      ipFam,
			GeoSource:     pkgnetintel.GeoSourceCountry,
			AnycastStatus: t.AnycastStatus,
		})
		preds[n.NodeID] = res
		qScore := ComputeQualityScore(res)
		if qScore > bestScore {
			bestScore = qScore
			bestNode = n.NodeID
		}
	}
	return bestNode, preds
}

func isProbeStateBlocked(now time.Time, st *networkquality.OpenFlareProbeTargetState) bool {
	if st == nil {
		return false
	}
	if st.NextProbeAt != nil && now.Before(*st.NextProbeAt) {
		return true
	}
	if st.LastProbedAt != nil && now.Sub(*st.LastProbedAt) < autoProbeMinCooldown {
		return true
	}
	return false
}

func isProbeMeasurementFresh(now time.Time, st *networkquality.OpenFlareProbeTargetState, pred PredictionResult) bool {
	if st == nil || st.LastSuccessAt == nil {
		return false
	}
	return now.Sub(*st.LastSuccessAt) < autoProbeFreshSkipAge && pred.Confidence >= autoProbeFreshMinConfidence
}

func scoreProbeCandidate(
	now time.Time,
	heat float64,
	isOptimalNode bool,
	st *networkquality.OpenFlareProbeTargetState,
	pred PredictionResult,
) float64 {
	uncertainty := math.Max(autoProbeMinUncertainty, 1.0-pred.Confidence)
	if pred.CandidateDispersionMs > 0 {
		uncertainty += pred.CandidateDispersionMs / autoProbeDispersionScaleMs
	}
	if pred.ErrorMs != nil && *pred.ErrorMs > 0 {
		uncertainty += *pred.ErrorMs / autoProbeDispersionScaleMs
	}
	uncertainty = math.Min(autoProbeMaxUncertainty, uncertainty)

	staleness := autoProbeNeverProbedStaleFactor
	if st != nil && st.LastSuccessAt != nil {
		hours := math.Max(0, now.Sub(*st.LastSuccessAt).Hours())
		staleness = math.Min(autoProbeNeverProbedStaleFactor, autoProbeStaleBaseFactor+hours/autoProbeStaleHalfHours)
	}

	explore := 1.0
	if !isOptimalNode && (st == nil || st.LastSuccessAt == nil || now.Sub(*st.LastSuccessAt) >= autoProbeExploreStaleAge) &&
		pred.Confidence < autoProbeOptimalConfFloor {
		explore = autoProbeExploreBonus
	}
	return heat * uncertainty * staleness * explore
}

func probePacketCost(proto string) int {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case networkquality.ProbeProtoICMP, networkquality.ProbeProtoTCP:
		return autoProbePingPacketCost
	default:
		return autoProbeTraceroutePacketCost
	}
}

func dispatchBudgetedCandidates(
	ctx context.Context,
	now time.Time,
	candidates []probeScheduleCandidate,
) (dispatched, usedTargets, usedPackets int) {
	nodeDispatches := make(map[string]int)
	nodePackets := make(map[string]int)
	targetDispatches := make(map[uint]int)
	seenTargets := make(map[uint]struct{})

	for _, c := range candidates {
		if dispatched >= autoProbeGlobalDispatchBudget {
			break
		}
		if nodeDispatches[c.node.NodeID] >= autoProbeMaxTargetsPerNode {
			continue
		}
		if nodePackets[c.node.NodeID]+c.packetCost > autoProbeMaxPacketCostPerNode {
			continue
		}
		if targetDispatches[c.target.ID] >= autoProbeMaxNodesPerTarget {
			continue
		}

		probeID := autoProbeIDPrefix + uuid.NewString()
		dispatch := buildAutoProbeDispatch(probeID, c.target)
		recordAutoProbeMeta(probeID, autoProbeTargetMeta{
			targetID:      c.target.ID,
			anycastStatus: strings.ToLower(strings.TrimSpace(c.target.AnycastStatus)),
			port:          c.target.Port,
		})
		if !dispatchNetProbeFn(ctx, c.node.NodeID, dispatch) {
			consumeAutoProbeMeta(probeID)
			continue
		}
		if err := networkquality.MarkOpenFlareProbeDispatched(ctx, c.node.NodeID, c.target.ID, now, now.Add(autoProbeMinCooldown)); err != nil {
			logger.WarnF(ctx, "[NetQuality] failed to mark probe dispatch state (node=%s target=%d): %v", c.node.NodeID, c.target.ID, err)
		}

		dispatched++
		usedPackets += c.packetCost
		nodeDispatches[c.node.NodeID]++
		nodePackets[c.node.NodeID] += c.packetCost
		targetDispatches[c.target.ID]++
		seenTargets[c.target.ID] = struct{}{}
	}
	return dispatched, len(seenTargets), usedPackets
}

func buildAutoProbeDispatch(probeID string, target *networkquality.OpenFlareProbeTarget) protocol.NetProbeTaskDispatch {
	timeoutMs := autoProbeTimeoutMs
	proto := strings.ToLower(strings.TrimSpace(target.ProbeProto))
	var portPtr *uint16
	if target.Port > 0 && target.Port <= int(math.MaxUint16) {
		p := uint16(target.Port) //nolint:gosec // validated 1..65535
		portPtr = &p
	}

	if proto == networkquality.ProbeProtoICMP || proto == networkquality.ProbeProtoTCP {
		intervalMs := autoProbePingIntervalMs
		return protocol.NetProbeTaskDispatch{
			ProbeID: probeID,
			Kind:    probeKindPingBatch,
			Ping: &protocol.PingBatchRequest{
				Protocol:   proto,
				Target:     target.IP,
				Port:       portPtr,
				Count:      autoProbePingCount,
				IntervalMs: intervalMs,
				TimeoutMs:  &timeoutMs,
			},
		}
	}

	traceProto := networkquality.ProbeProtoICMP
	if portPtr != nil {
		traceProto = networkquality.ProbeProtoTCP
	}
	return protocol.NetProbeTaskDispatch{
		ProbeID: probeID,
		Kind:    probeKindTraceroute,
		Traceroute: &protocol.TracerouteRequest{
			Target:       target.IP,
			Protocol:     traceProto,
			Port:         portPtr,
			MaxHops:      autoProbeMaxHops,
			ProbesPerHop: autoProbeProbesPerHop,
			TimeoutMs:    &timeoutMs,
		},
	}
}
