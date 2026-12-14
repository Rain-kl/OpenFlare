// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

const (
	// NetQualityRollupTask is the Asynq task name for blending quality samples into the matrix.
	NetQualityRollupTask = "openflare:netquality_rollup"
	// TaskTypeNetQualityRollup is the admin task type for quality matrix rollup.
	TaskTypeNetQualityRollup = "of_netquality_rollup"

	rollupLookbackWindow    = 24 * time.Hour
	rollupStaleRetention    = 7 * 24 * time.Hour
	staleConfidenceDecay    = 0.5
	rollupHalfLifeHours     = 6.0
	ewmaHalfLifeHours       = 2.0
	ewmaZeroDtAlpha         = 0.25
	maxRollupTraces         = 5000
	onlineWindow            = 2 * time.Minute
	minSampleConfidence     = 0.1
	maxSampleConfidence     = 0.99
	legacyMaxConfidence     = 0.45
	confidenceHalfSamples   = 20.0
	maxLossPenaltyRatio     = 0.85
	tcpRetransPenaltyFactor = 1.5
	probeLossPenaltyFactor  = 2.0
	qualityScoreRTTScale    = 80.0
	minQualityScore         = 1.0
	maxQualityScore         = 100.0
	defaultCityAccuracyKm   = 25.0
	prefixConfidenceBase    = 0.55
	prefixConfidenceSpan    = 0.45
	prefixConfidenceHalf    = 4.0
	probeProtoTCP           = "tcp"
	probeProtoICMP          = "icmp"
)

var rollupGeneration atomic.Uint64

// CurrentRollupGeneration returns the monotonically increasing Rollup snapshot generation counter.
func CurrentRollupGeneration() uint64 {
	return rollupGeneration.Load()
}

// NetQualityRollupMeta describes the quality matrix aggregation task in the admin task catalog.
var NetQualityRollupMeta = task.TaskMeta{
	Type:         TaskTypeNetQualityRollup,
	AsynqTask:    NetQualityRollupTask,
	Name:         "OpenFlare network quality matrix rollup",
	Description:  "Aggregate passive TCP RTT and active probes into two-level (country/region) measured rows in of_network_quality_matrix",
	SupportsTime: false,
	MaxRetry:     task.DefaultMaxRetry,
	Queue:        task.QueueDefault,
	Retryable:    true,
}

// RollupHandler executes scheduled or manual network quality matrix rollups.
type RollupHandler struct{}

// Execute runs network quality matrix aggregation.
func (h *RollupHandler) Execute(ctx context.Context, _ []byte) (*task.TaskResult, error) {
	task.AppendLog(ctx, "Starting network quality matrix rollup")
	summary, err := RunRollup(ctx)
	if err != nil {
		task.AppendLog(ctx, "Network quality matrix rollup failed: %v", err)
		return nil, err
	}
	detailBytes, _ := json.Marshal(summary)
	if summary.Skipped {
		msg := "Network quality analysis is disabled; skipped quality matrix rollup"
		task.AppendLog(ctx, "%s", msg)
		return &task.TaskResult{
			Message: msg,
			Detail:  string(detailBytes),
		}, nil
	}
	msg := fmt.Sprintf(
		"Network quality rollup finished: samples=%d measured_rows=%d written=%d skipped_unchanged=%d pruned=%d (%dms)",
		summary.SamplesRead,
		summary.MeasuredRows,
		summary.WrittenRows,
		summary.SkippedUnchangedRows,
		summary.PrunedRows,
		summary.DurationMs,
	)
	task.AppendLog(ctx, "%s", msg)
	return &task.TaskResult{
		Message: msg,
		Detail:  string(detailBytes),
	}, nil
}

// RollupSummary reports counts from one matrix rollup cycle.
type RollupSummary struct {
	Skipped              bool  `json:"skipped,omitempty"`
	SamplesRead          int   `json:"samples_read"`
	MeasuredRows         int   `json:"measured_rows"`
	WrittenRows          int   `json:"written_rows,omitempty"`
	SkippedUnchangedRows int   `json:"skipped_unchanged_rows,omitempty"`
	PredictedRows        int   `json:"predicted_rows"`
	PrunedRows           int64 `json:"pruned_rows"`
	DurationMs           int64 `json:"duration_ms"`
}

type matrixGroupKey struct {
	nodeID           string
	clientASN        uint32
	clientCountry    string
	clientRegion     string
	ipFamily         string
	aggregationLevel string
}

type tracePathKey struct {
	nodeID        string
	targetASN     uint32
	targetCountry string
	targetRegion  string
	ipFamily      string
}

const (
	ewmaSourceTCPPassive = iota
	ewmaSourceTCPActive
	ewmaSourceICMPActive
	ewmaSourceTraceroute
	ewmaSourceCount
)

type ewmaStreamAccum struct {
	count     int
	sum       float64
	remWeight float64
	prevTime  time.Time
	prevRTT   float64
}

func (a *ewmaStreamAccum) addReverse(capturedAt time.Time, rttMs float64) {
	if rttMs <= 0 {
		return
	}
	if a.count == 0 {
		a.count = 1
		a.remWeight = 1.0
		a.prevTime = capturedAt
		a.prevRTT = rttMs
		return
	}
	dtHours := max(0.0, a.prevTime.Sub(capturedAt).Hours())
	alpha := max(ewmaZeroDtAlpha, 1.0-math.Exp(-dtHours/ewmaHalfLifeHours))
	a.sum += a.remWeight * alpha * a.prevRTT
	a.remWeight *= 1.0 - alpha
	a.prevTime = capturedAt
	a.prevRTT = rttMs
	a.count++
}

func (a *ewmaStreamAccum) value() float64 {
	if a.count == 0 {
		return 0
	}
	return a.sum + a.remWeight*a.prevRTT
}

func ewmaSourceIndex(source string) int {
	switch source {
	case networkquality.SourceTCPPassive:
		return ewmaSourceTCPPassive
	case networkquality.SourceTCPActive:
		return ewmaSourceTCPActive
	case networkquality.SourceICMPActive:
		return ewmaSourceICMPActive
	case networkquality.SourceTraceroute:
		return ewmaSourceTraceroute
	default:
		return -1
	}
}

type pairAccum struct {
	nodeID           string
	nodeASN          uint32
	clientASN        uint32
	clientCountry    string
	clientRegion     string
	ipFamily         string
	aggregationLevel string

	hasV2Hist    bool
	prefixSketch PrefixSketch
	legacyMaxPfx int

	centroid     pkgnetintel.SphericalCentroid
	geoAccSum    float64
	geoAccWeight float64
	geoSource    string

	// Passive TCP (v2 histogram + v1 fallback)
	tcpHist         WeightedLogHistogram64
	tcpWeightSum    float64
	tcpMinRTTMs     float64
	tcpRetransSum   float64
	tcpSamples      int
	tcpLastSeenAt   *time.Time
	tcpLegacyWeight float64
	tcpLegacyP50Sum float64
	tcpLegacyP95Sum float64

	// Active TCP
	tcpActiveHist       WeightedLogHistogram64
	tcpActiveWeightSum  float64
	tcpActiveLossSum    float64
	tcpActiveSamples    int
	tcpActiveLastSeenAt *time.Time
	tcpActiveLegWeight  float64
	tcpActiveLegP50Sum  float64

	// Active ICMP
	icmpActiveHist       WeightedLogHistogram64
	icmpActiveWeightSum  float64
	icmpActiveLossSum    float64
	icmpActiveSamples    int
	icmpActiveLastSeenAt *time.Time
	icmpActiveLegWeight  float64
	icmpActiveLegP50Sum  float64

	// Active Traceroute
	traceHist       WeightedLogHistogram64
	traceWeightSum  float64
	traceLossSum    float64
	traceHopSum     float64
	traceSamples    int
	traceLastSeenAt *time.Time
	traceASPathJSON string
	traceLegWeight  float64
	traceLegP50Sum  float64

	ewmaBySource [ewmaSourceCount]ewmaStreamAccum
	ewmaAny      ewmaStreamAccum

	shortWin   windowGroup
	instantWin windowGroup
}

func (acc *pairAccum) resolveEWMA(preferredSource string) float64 {
	if idx := ewmaSourceIndex(preferredSource); idx >= 0 && acc.ewmaBySource[idx].count > 0 {
		return acc.ewmaBySource[idx].value()
	}
	return acc.ewmaAny.value()
}

type rollupContext struct {
	nodeByID   map[string]cpnode.OpenFlareNode
	tracePaths map[tracePathKey]string
	prevByKey  map[matrixGroupKey]*networkquality.OpenFlareNetworkQualityMatrix
}

func loadRollupContext(ctx context.Context, now time.Time) (*rollupContext, error) {
	since := now.Add(-rollupLookbackWindow)
	traces, err := networkquality.ListRecentOpenFlareTracerouteRecordsSince(ctx, since, maxRollupTraces)
	if err != nil {
		logger.WarnF(ctx, "[NetQuality] list recent traceroute records warning: %v", err)
		traces = nil
	}
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	prevRows, err := networkquality.ListOpenFlareNetworkQualityMatrixMeasured(ctx)
	if err != nil {
		logger.WarnF(ctx, "[NetQuality] list previous measured matrix rows warning: %v", err)
		prevRows = nil
	}

	nodeByID := make(map[string]cpnode.OpenFlareNode, len(nodes))
	for i := range nodes {
		n := nodes[i]
		if n.ASN == 0 && strings.TrimSpace(n.IP) != "" {
			netintel.EnrichNodeASN(&n)
		}
		nodeByID[n.NodeID] = n
	}

	prevByKey := make(map[matrixGroupKey]*networkquality.OpenFlareNetworkQualityMatrix, len(prevRows))
	for _, row := range prevRows {
		if row == nil || strings.TrimSpace(row.NodeID) == "" || row.ClientASN == 0 {
			continue
		}
		prevByKey[matrixGroupKeyForRow(row)] = row
	}

	return &rollupContext{
		nodeByID:   nodeByID,
		tracePaths: latestTracePaths(traces),
		prevByKey:  prevByKey,
	}, nil
}

func matrixGroupKeyForRow(row *networkquality.OpenFlareNetworkQualityMatrix) matrixGroupKey {
	return matrixGroupKey{
		nodeID:           strings.TrimSpace(row.NodeID),
		clientASN:        row.ClientASN,
		clientCountry:    strings.ToUpper(strings.TrimSpace(row.ClientCountry)),
		clientRegion:     strings.ToUpper(strings.TrimSpace(row.ClientRegion)),
		ipFamily:         normalizePredictorIPFamily(row.IPFamily),
		aggregationLevel: normalizePredictorAggLevel(row.AggregationLevel),
	}
}

func streamAndAccumulateRollupGroups(
	ctx context.Context,
	rc *rollupContext,
	now time.Time,
) (map[matrixGroupKey]*pairAccum, int, error) {
	since := now.Add(-rollupLookbackWindow)
	groups := make(map[matrixGroupKey]*pairAccum)
	var beforeTime *time.Time
	var beforeID uint64
	totalRead := 0
	for totalRead < maxRollupTotalSamples {
		pageLimit := min(rollupSamplePageSize, maxRollupTotalSamples-totalRead)
		page, err := networkquality.ListOpenFlareNetworkQualitySamplesPage(ctx, since, beforeTime, beforeID, pageLimit)
		if err != nil {
			return nil, 0, fmt.Errorf("list quality samples: %w", err)
		}
		if len(page) == 0 {
			break
		}
		totalRead += len(page)
		accumulateSamplePage(groups, page, rc, now)
		if len(page) < pageLimit {
			break
		}
		last := page[len(page)-1]
		if last.CapturedAt.IsZero() {
			break
		}
		t := last.CapturedAt
		beforeTime = &t
		beforeID = last.ID
	}
	if totalRead >= maxRollupTotalSamples {
		logger.WarnF(ctx, "[NetQuality] rollup sample load reached cap (%d since %s); excess samples truncated", maxRollupTotalSamples, since.UTC().Format(time.RFC3339))
	}
	return groups, totalRead, nil
}

type decodedSampleObs struct {
	hist           *LogHistogram64
	hasV2Hist      bool
	pointRTT       float64
	prefixSketch   *PrefixSketch
	hasSketchField bool
	decay          float64
	capturedAt     time.Time
	now            time.Time
}

func accumulateSamplePage(
	groups map[matrixGroupKey]*pairAccum,
	page []analyticsmodel.NetworkQualitySample,
	rc *rollupContext,
	now time.Time,
) {
	for i := range page {
		s := &page[i]
		nodeID := strings.TrimSpace(s.NodeID)
		if nodeID == "" || s.ClientASN == 0 {
			continue
		}

		country := strings.ToUpper(strings.TrimSpace(s.ClientCountry))
		if country == "" {
			if info := netintel.LookupASN(s.ClientASN); info != nil && info.Country != "" {
				country = strings.ToUpper(strings.TrimSpace(info.Country))
			}
		}
		rawRegion := pkgnetintel.FormatSubdivisionCode(country, s.ClientRegion)
		ipFamily := strings.ToLower(strings.TrimSpace(s.IPFamily))
		if ipFamily == "" {
			ipFamily = pkgnetintel.IPFamilyUnknown
		}

		capturedAt := resolveSampleTime(s.CapturedAt, s.CreatedAt, now)
		ageHours := max(0.0, now.Sub(capturedAt).Hours())
		decay := math.Exp(-math.Ln2 * ageHours / rollupHalfLifeHours)

		// Decode histogram and prefix sketch once per sample before fanning into country/region/window buckets.
		decodedHist, hasV2Hist := decodeSampleHistogram(s)
		decodedSketch, hasSketchField := decodeSamplePrefixSketch(s)
		pointRTT := s.RTTP50Ms
		if decodedHist != nil {
			pointRTT = decodedHist.Quantile(percentileMedian)
		}
		obs := decodedSampleObs{
			hist:           decodedHist,
			hasV2Hist:      hasV2Hist,
			pointRTT:       pointRTT,
			prefixSketch:   decodedSketch,
			hasSketchField: hasSketchField,
			decay:          decay,
			capturedAt:     capturedAt,
			now:            now,
		}

		// Always aggregate into country-level row (region = "").
		countryKey := matrixGroupKey{
			nodeID:           nodeID,
			clientASN:        s.ClientASN,
			clientCountry:    country,
			clientRegion:     "",
			ipFamily:         ipFamily,
			aggregationLevel: networkquality.QualityAggregationLevelCountry,
		}
		countryAcc := ensurePairAccum(groups, countryKey, rc, s.NodeASN)
		applySampleToPair(countryAcc, s, obs)

		// Additionally aggregate into region-level row only when country is in drilldown whitelist and region is known.
		if rawRegion != "" && pkgnetintel.IsRegionDrilldownCountry(country) {
			regionKey := matrixGroupKey{
				nodeID:           nodeID,
				clientASN:        s.ClientASN,
				clientCountry:    country,
				clientRegion:     rawRegion,
				ipFamily:         ipFamily,
				aggregationLevel: networkquality.QualityAggregationLevelRegion,
			}
			regionAcc := ensurePairAccum(groups, regionKey, rc, s.NodeASN)
			applySampleToPair(regionAcc, s, obs)
		}
	}
}

func resolveSampleTime(captured, created, fallback time.Time) time.Time {
	if !captured.IsZero() {
		return captured
	}
	if !created.IsZero() {
		return created
	}
	return fallback
}

func ensurePairAccum(
	groups map[matrixGroupKey]*pairAccum,
	key matrixGroupKey,
	rc *rollupContext,
	sampleNodeASN uint32,
) *pairAccum {
	acc := groups[key]
	if acc != nil {
		return acc
	}
	nodeASN := sampleNodeASN
	if n, ok := rc.nodeByID[key.nodeID]; ok && n.ASN > 0 {
		nodeASN = n.ASN
	}
	acc = &pairAccum{
		nodeID:           key.nodeID,
		nodeASN:          nodeASN,
		clientASN:        key.clientASN,
		clientCountry:    key.clientCountry,
		clientRegion:     key.clientRegion,
		ipFamily:         key.ipFamily,
		aggregationLevel: key.aggregationLevel,
		traceASPathJSON:  resolveTracePath(rc.tracePaths, key),
	}
	groups[key] = acc
	return acc
}

func resolveTracePath(paths map[tracePathKey]string, key matrixGroupKey) string {
	candidates := []tracePathKey{
		{nodeID: key.nodeID, targetASN: key.clientASN, targetCountry: key.clientCountry, targetRegion: key.clientRegion, ipFamily: key.ipFamily},
		{nodeID: key.nodeID, targetASN: key.clientASN, targetCountry: key.clientCountry, targetRegion: "", ipFamily: key.ipFamily},
		{nodeID: key.nodeID, targetASN: key.clientASN, targetCountry: key.clientCountry, targetRegion: "", ipFamily: pkgnetintel.IPFamilyUnknown},
	}
	for _, c := range candidates {
		if path, ok := paths[c]; ok && strings.TrimSpace(path) != "" {
			return path
		}
	}
	return ""
}

func applySampleToPair(acc *pairAccum, s *analyticsmodel.NetworkQualitySample, obs decodedSampleObs) {
	sampleCount := max(1, int(s.SampleCount))
	bucketWeight := obs.decay * math.Max(1.0, math.Log1p(float64(sampleCount)))

	accumulateSamplePrefixes(acc, s, obs.prefixSketch, obs.hasSketchField)
	accumulateSampleGeo(acc, s, obs.decay)
	if obs.hasV2Hist {
		acc.hasV2Hist = true
	}

	if obs.pointRTT > 0 {
		acc.ewmaAny.addReverse(obs.capturedAt, obs.pointRTT)
		if idx := ewmaSourceIndex(s.Source); idx >= 0 {
			acc.ewmaBySource[idx].addReverse(obs.capturedAt, obs.pointRTT)
		}
	}

	accumulateSampleSource(acc, s, obs.hist, obs.decay, bucketWeight, sampleCount, obs.capturedAt)

	age := max(time.Duration(0), obs.now.Sub(obs.capturedAt))
	if age <= shortLatencyWindow {
		shortDecay := math.Exp(-math.Ln2 * age.Minutes() / shortHalfLifeMinutes)
		shortWeight := shortDecay * math.Max(1.0, math.Log1p(float64(sampleCount)))
		applySampleToWindowGroup(&acc.shortWin, s, obs.hist, obs.prefixSketch, obs.hasSketchField, shortDecay, shortWeight, sampleCount)
	}
	if age <= instantLatencyWindow {
		instantWeight := math.Max(1.0, math.Log1p(float64(sampleCount)))
		applySampleToWindowGroup(&acc.instantWin, s, obs.hist, obs.prefixSketch, obs.hasSketchField, 1.0, instantWeight, sampleCount)
	}
}

func accumulateSamplePrefixes(acc *pairAccum, s *analyticsmodel.NetworkQualitySample, decodedSketch *PrefixSketch, hasSketchField bool) {
	if hasSketchField {
		if decodedSketch != nil {
			acc.prefixSketch.Union(decodedSketch)
		}
		return
	}
	if int(s.DistinctPrefixCount) > acc.legacyMaxPfx {
		acc.legacyMaxPfx = int(s.DistinctPrefixCount)
	}
}

func decodeSamplePrefixSketch(s *analyticsmodel.NetworkQualitySample) (*PrefixSketch, bool) {
	if strings.TrimSpace(s.PrefixSketch) == "" {
		return nil, false
	}
	sk, err := DecodePrefixSketch(s.PrefixSketch)
	if err != nil {
		return nil, true
	}
	return sk, true
}

func accumulateSampleGeo(acc *pairAccum, s *analyticsmodel.NetworkQualitySample, decay float64) {
	if s.ClientLat == nil || s.ClientLon == nil {
		return
	}
	accKm := normalizeSampleGeoAccuracy(s.GeoAccuracyKm, s.GeoSource)
	geoW := decay / math.Max(minAccuracyWeightFloorKm, accKm)
	acc.centroid.Add(*s.ClientLat, *s.ClientLon, geoW)
	acc.geoAccSum += accKm * geoW
	acc.geoAccWeight += geoW
	if acc.geoSource == "" || (acc.geoSource != pkgnetintel.GeoSourceCity && s.GeoSource == pkgnetintel.GeoSourceCity) {
		acc.geoSource = strings.TrimSpace(s.GeoSource)
	}
}

func normalizeSampleGeoAccuracy(accKm float64, geoSource string) float64 {
	if accKm > 0 {
		return accKm
	}
	if strings.EqualFold(geoSource, pkgnetintel.GeoSourceCity) {
		return defaultCityAccuracyKm
	}
	return minGeoSourceWeightFallback
}

func decodeSampleHistogram(s *analyticsmodel.NetworkQualitySample) (*LogHistogram64, bool) {
	if s.StatsVersion < networkquality.StatsVersionHist64 || strings.TrimSpace(s.RTTHist) == "" {
		return nil, false
	}
	h, err := DecodeLogHistogram64(s.RTTHist)
	if err != nil || h.Count == 0 {
		return nil, false
	}
	return h, true
}

func accumulateSampleSource(
	acc *pairAccum,
	s *analyticsmodel.NetworkQualitySample,
	decodedHist *LogHistogram64,
	decay float64,
	bucketWeight float64,
	sampleCount int,
	capturedAt time.Time,
) {
	t := capturedAt
	switch s.Source {
	case networkquality.SourceTCPPassive:
		acc.tcpSamples += sampleCount
		addHistOrLegacy(decodedHist, &acc.tcpHist, decay, s.RTTP50Ms, bucketWeight, &acc.tcpLegacyWeight, &acc.tcpLegacyP50Sum)
		if decodedHist == nil && s.RTTP50Ms > 0 {
			acc.tcpLegacyP95Sum += s.RTTP95Ms * bucketWeight
		}
		acc.tcpWeightSum += bucketWeight
		acc.tcpRetransSum += s.RetransRate * bucketWeight
		if s.RTTMinMs > 0 && (acc.tcpMinRTTMs == 0 || s.RTTMinMs < acc.tcpMinRTTMs) {
			acc.tcpMinRTTMs = s.RTTMinMs
		}
		acc.tcpLastSeenAt = maxTimePtr(acc.tcpLastSeenAt, t)
	case networkquality.SourceTCPActive:
		acc.tcpActiveSamples += sampleCount
		addHistOrLegacy(decodedHist, &acc.tcpActiveHist, decay, s.RTTP50Ms, bucketWeight, &acc.tcpActiveLegWeight, &acc.tcpActiveLegP50Sum)
		acc.tcpActiveWeightSum += bucketWeight
		acc.tcpActiveLossSum += s.LossRate * bucketWeight
		acc.tcpActiveLastSeenAt = maxTimePtr(acc.tcpActiveLastSeenAt, t)
	case networkquality.SourceICMPActive:
		acc.icmpActiveSamples += sampleCount
		addHistOrLegacy(decodedHist, &acc.icmpActiveHist, decay, s.RTTP50Ms, bucketWeight, &acc.icmpActiveLegWeight, &acc.icmpActiveLegP50Sum)
		acc.icmpActiveWeightSum += bucketWeight
		acc.icmpActiveLossSum += s.LossRate * bucketWeight
		acc.icmpActiveLastSeenAt = maxTimePtr(acc.icmpActiveLastSeenAt, t)
	default:
		acc.traceSamples += sampleCount
		addHistOrLegacy(decodedHist, &acc.traceHist, decay, s.RTTP50Ms, bucketWeight, &acc.traceLegWeight, &acc.traceLegP50Sum)
		acc.traceWeightSum += bucketWeight
		acc.traceLossSum += s.LossRate * bucketWeight
		acc.traceHopSum += float64(s.HopCount) * bucketWeight
		acc.traceLastSeenAt = maxTimePtr(acc.traceLastSeenAt, t)
	}
}

func addHistOrLegacy(
	decodedHist *LogHistogram64,
	targetHist *WeightedLogHistogram64,
	decay float64,
	p50Ms float64,
	bucketWeight float64,
	legWeight *float64,
	legP50Sum *float64,
) {
	if decodedHist != nil {
		targetHist.AddHistogram(decodedHist, decay)
		return
	}
	if p50Ms > 0 {
		*legWeight += bucketWeight
		*legP50Sum += p50Ms * bucketWeight
	}
}

func maxTimePtr(existing *time.Time, candidate time.Time) *time.Time {
	if existing == nil || candidate.After(*existing) {
		t := candidate
		return &t
	}
	return existing
}

// RegisterTasks registers network quality async task handlers and metadata.
func RegisterTasks() {
	task.RegisterAll(
		task.Definition{Type: NetQualityRollupTask, Handler: &RollupHandler{}, Meta: NetQualityRollupMeta},
		task.Definition{Type: NetQualityProbeTask, Handler: &ProbeHandler{}, Meta: NetQualityProbeMeta},
	)
}
