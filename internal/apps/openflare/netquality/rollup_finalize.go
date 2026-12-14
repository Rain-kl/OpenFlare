// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

// RunRollup aggregates passive and active observations from the last 24h into measured-only
// two-level (country/region) rows in of_network_quality_matrix without creating an empty-table window.
func RunRollup(ctx context.Context) (*RollupSummary, error) {
	started := time.Now()
	if !db.Available(ctx) {
		return nil, fmt.Errorf("database not initialized")
	}
	if !settings.IsNetworkQualityEnabled(ctx) {
		return &RollupSummary{
			Skipped:    true,
			DurationMs: time.Since(started).Milliseconds(),
		}, nil
	}
	if err := FlushNow(ctx); err != nil {
		logger.WarnF(ctx, "[NetQuality] pre-rollup passive flush warning: %v", err)
	}

	now := time.Now().UTC()
	rc, err := loadRollupContext(ctx, now)
	if err != nil {
		return nil, err
	}
	groups, samplesRead, err := streamAndAccumulateRollupGroups(ctx, rc, now)
	if err != nil {
		return nil, err
	}

	rows := make([]*networkquality.OpenFlareNetworkQualityMatrix, 0, len(groups)+len(rc.prevByKey))
	for key, acc := range groups {
		rows = append(rows, finalizeMeasuredRow(acc, rc.nodeByID[key.nodeID], rc.prevByKey[key], now))
	}
	for key, prev := range rc.prevByKey {
		if _, ok := groups[key]; ok || prev == nil || prev.LastObservedAt == nil {
			continue
		}
		if prev.StatsVersion < networkquality.StatsVersionHist64 || now.Sub(*prev.LastObservedAt) > rollupStaleRetention {
			continue
		}
		staleRow := *prev
		staleRow.ID = 0
		if staleRow.QualityState != networkquality.QualityStateStale {
			staleRow.Confidence = round4(prev.Confidence * staleConfidenceDecay)
		}
		staleRow.QualityState = networkquality.QualityStateStale
		staleRow.ConsecutiveGoodWindows = 0
		rows = append(rows, &staleRow)
	}
	assignExplorePriorities(rows, rc.nodeByID, now)

	changedRows := filterChangedMatrixRows(rows, rc.prevByKey)
	skippedUnchanged := len(rows) - len(changedRows)

	pruned, err := networkquality.ReplaceOpenFlareNetworkQualityMatrixSnapshot(ctx, changedRows, now.Add(-rollupStaleRetention))
	if err != nil {
		return nil, fmt.Errorf("replace network quality matrix snapshot: %w", err)
	}
	if len(changedRows) > 0 || pruned > 0 {
		rollupGeneration.Add(1)
	}

	return &RollupSummary{
		SamplesRead:          samplesRead,
		MeasuredRows:         len(rows),
		WrittenRows:          len(changedRows),
		SkippedUnchangedRows: skippedUnchanged,
		PredictedRows:        0,
		PrunedRows:           pruned,
		DurationMs:           time.Since(started).Milliseconds(),
	}, nil
}

func selectPrimaryProbeMetric(
	acc *pairAccum,
	tcpActiveP50, tcpActiveLoss, icmpActiveP50, icmpActiveLoss, traceP50, traceLoss float64,
) (rttP50, loss float64, samples int, proto string, lastSeen *time.Time) {
	switch {
	case acc.tcpActiveSamples > 0 && tcpActiveP50 > 0:
		return tcpActiveP50, tcpActiveLoss, acc.tcpActiveSamples, probeProtoTCP, acc.tcpActiveLastSeenAt
	case acc.icmpActiveSamples > 0 && icmpActiveP50 > 0:
		return icmpActiveP50, icmpActiveLoss, acc.icmpActiveSamples, probeProtoICMP, acc.icmpActiveLastSeenAt
	case acc.traceSamples > 0 && traceP50 > 0:
		return traceP50, traceLoss, acc.traceSamples, networkquality.SourceTraceroute, acc.traceLastSeenAt
	default:
		return 0, 0, 0, "", nil
	}
}

func selectEffectiveLatencySource(
	tcpP50, tcpRetrans, tcpActiveP50, tcpActiveLoss, icmpActiveP50, icmpActiveLoss, traceP50, traceLoss float64,
) (effectiveRTT float64, measurementSource string, primaryLoss float64) {
	switch {
	case tcpP50 > 0:
		return tcpP50, networkquality.SourceTCPPassive, tcpRetrans
	case tcpActiveP50 > 0:
		return tcpActiveP50, networkquality.SourceTCPActive, tcpActiveLoss
	case icmpActiveP50 > 0:
		return icmpActiveP50, networkquality.SourceICMPActive, icmpActiveLoss
	case traceP50 > 0:
		return traceP50, networkquality.SourceTraceroute, traceLoss
	default:
		return 0, networkquality.MeasurementSourceNone, 0
	}
}

func computeRowConfidenceAndScore(
	totalSamples, distinctPrefixes, statsVersion int,
	effectiveRTT, tcpP50, tcpP95, tcpRetrans, primaryLoss float64,
	measurementSource string,
	age time.Duration,
) (confidence, qualityScore float64) {
	sampleFactor := 1.0 - math.Exp(-float64(totalSamples)/confidenceHalfSamples)
	prefixFactor := 1.0
	if distinctPrefixes > 0 {
		prefixFactor = math.Min(1.0, prefixConfidenceBase+prefixConfidenceSpan*(1.0-math.Exp(-float64(distinctPrefixes)/prefixConfidenceHalf)))
	}
	confidence = sampleFactor * prefixFactor * ageFreshnessFactor(age)
	confidence = math.Max(minSampleConfidence, math.Min(maxSampleConfidence, confidence))
	if statsVersion < networkquality.StatsVersionHist64 {
		confidence = math.Min(confidence, legacyMaxConfidence)
	}

	scoredRTT := effectiveRTT
	if tcpP95 > effectiveRTT && effectiveRTT > 0 && measurementSource == networkquality.SourceTCPPassive {
		p95W := computeDynamicP95Weight(totalSamples, distinctPrefixes)
		scoredRTT += p95W * (tcpP95 - effectiveRTT)
	} else if tcpP95 > tcpP50 && tcpP50 > 0 && measurementSource == networkquality.SourceTCPPassive {
		p95W := computeDynamicP95Weight(totalSamples, distinctPrefixes)
		scoredRTT += p95W * (tcpP95 - tcpP50)
	}
	lossPenalty := math.Min(maxLossPenaltyRatio, tcpRetrans*tcpRetransPenaltyFactor+primaryLoss*probeLossPenaltyFactor)
	qualityScore = math.Max(minQualityScore, (maxQualityScore/(1.0+scoredRTT/qualityScoreRTTScale))*(1.0-lossPenalty))
	return confidence, qualityScore
}

func finalizeMeasuredRow(
	acc *pairAccum,
	node cpnode.OpenFlareNode,
	prev *networkquality.OpenFlareNetworkQualityMatrix,
	now time.Time,
) *networkquality.OpenFlareNetworkQualityMatrix {
	var tcpP50, tcpP95, tcpRetrans float64
	if acc.tcpHist.TotalWeight > 0 {
		tcpP50 = acc.tcpHist.Quantile(percentileMedian)
		tcpP95 = acc.tcpHist.Quantile(percentileP95)
	} else if acc.tcpLegacyWeight > 0 {
		tcpP50 = acc.tcpLegacyP50Sum / acc.tcpLegacyWeight
		tcpP95 = acc.tcpLegacyP95Sum / acc.tcpLegacyWeight
	}
	if acc.tcpWeightSum > 0 {
		tcpRetrans = acc.tcpRetransSum / acc.tcpWeightSum
	}

	tcpActiveP50, tcpActiveLoss := resolveSourceRTTAndLoss(&acc.tcpActiveHist, acc.tcpActiveLegP50Sum, acc.tcpActiveLegWeight, acc.tcpActiveLossSum, acc.tcpActiveWeightSum)
	icmpActiveP50, icmpActiveLoss := resolveSourceRTTAndLoss(&acc.icmpActiveHist, acc.icmpActiveLegP50Sum, acc.icmpActiveLegWeight, acc.icmpActiveLossSum, acc.icmpActiveWeightSum)
	traceP50, traceLoss := resolveSourceRTTAndLoss(&acc.traceHist, acc.traceLegP50Sum, acc.traceLegWeight, acc.traceLossSum, acc.traceWeightSum)

	var traceHops int
	if acc.traceWeightSum > 0 {
		traceHops = int(math.Round(acc.traceHopSum / acc.traceWeightSum))
	}

	probeRTTP50, probeLoss, probeSamples, probeProto, probeLastSeen := selectPrimaryProbeMetric(
		acc, tcpActiveP50, tcpActiveLoss, icmpActiveP50, icmpActiveLoss, traceP50, traceLoss,
	)
	baselineRTT, measurementSource, primaryLoss := selectEffectiveLatencySource(
		tcpP50, tcpRetrans, tcpActiveP50, tcpActiveLoss, icmpActiveP50, icmpActiveLoss, traceP50, traceLoss,
	)

	rttEWMA := acc.resolveEWMA(measurementSource)
	if rttEWMA <= 0 {
		rttEWMA = baselineRTT
	}

	asnName := ""
	if asnInfo := netintel.LookupASN(acc.clientASN); asnInfo != nil {
		asnName = asnInfo.Name
	}
	nodeASN := acc.nodeASN
	if nodeASN == 0 {
		nodeASN = node.ASN
	}
	asPathJSON := acc.traceASPathJSON
	if strings.TrimSpace(asPathJSON) == "" {
		asPathJSON = "[]"
	}
	distinctPrefixes := acc.prefixSketch.DistinctCount()
	if distinctPrefixes == 0 && acc.legacyMaxPfx > 0 {
		distinctPrefixes = acc.legacyMaxPfx
	}

	geoBaseRTTMs, geoAccuracyKm, geoSource, geoConfidence := computeGeoBaselineForRow(acc, node)
	lastObservedAt := latestTimePtr(acc.tcpLastSeenAt, acc.tcpActiveLastSeenAt, acc.icmpActiveLastSeenAt, acc.traceLastSeenAt)

	statsVersion := networkquality.StatsVersionLegacy
	if acc.hasV2Hist {
		statsVersion = networkquality.StatsVersionHist64
	}
	totalSamples := acc.tcpSamples + acc.tcpActiveSamples + acc.icmpActiveSamples + acc.traceSamples
	baselineSamples, baselineP95 := resolveBaselineSampleInfo(acc, measurementSource, totalSamples, baselineRTT, tcpP95)

	adaptive := resolveAdaptiveQualityState(acc, prev, now, adaptiveInputs{
		baselineRTT:       baselineRTT,
		baselineP95:       baselineP95,
		baselineLoss:      primaryLoss,
		baselineSamples:   baselineSamples,
		baselinePrefixes:  distinctPrefixes,
		rttEWMA:           rttEWMA,
		tcpMinRTT:         acc.tcpMinRTTMs,
		geoBaseRTT:        geoBaseRTTMs,
		geoBaseKnown:      node.GeoLatitude != nil && node.GeoLongitude != nil && geoConfidence > 0,
		measurementSource: measurementSource,
		lastObservedAt:    lastObservedAt,
	})

	activeRetrans := tcpRetrans
	activeLoss := adaptive.activeLoss
	if measurementSource == networkquality.SourceTCPPassive {
		activeRetrans = adaptive.activeLoss
	}
	confidence, qualityScore := computeRowConfidenceAndScore(
		adaptive.activeSamples, adaptive.activePrefixes, statsVersion,
		adaptive.effectiveRTT, adaptive.observedRTT, adaptive.activeP95, activeRetrans, activeLoss, measurementSource, adaptive.age,
	)

	return &networkquality.OpenFlareNetworkQualityMatrix{
		NodeID:                 acc.nodeID,
		NodeASN:                nodeASN,
		ClientASN:              acc.clientASN,
		ClientCountry:          acc.clientCountry,
		ClientRegion:           acc.clientRegion,
		IPFamily:               acc.ipFamily,
		AggregationLevel:       acc.aggregationLevel,
		StatsVersion:           statsVersion,
		ClientASNName:          asnName,
		TCPRTTP50Ms:            round2(tcpP50),
		TCPRTTP95Ms:            round2(tcpP95),
		TCPMinRTTMs:            round2(acc.tcpMinRTTMs),
		TCPRetransRate:         round4(tcpRetrans),
		TCPSampleCount:         acc.tcpSamples,
		TCPLastSeenAt:          acc.tcpLastSeenAt,
		ProbeRTTP50Ms:          round2(probeRTTP50),
		ProbeLossRate:          round4(probeLoss),
		ProbeSampleCount:       probeSamples,
		ProbeProto:             probeProto,
		ProbeLastSeenAt:        probeLastSeen,
		TraceRTTP50Ms:          round2(traceP50),
		TraceLossRate:          round4(traceLoss),
		TraceHopCount:          traceHops,
		TraceASPath:            asPathJSON,
		TraceSampleCount:       acc.traceSamples,
		TraceLastSeenAt:        acc.traceLastSeenAt,
		EffectiveRTTMs:         round2(adaptive.effectiveRTT),
		ObservedRTTMs:          round2(adaptive.observedRTT),
		PredictedRTTMs:         round2(adaptive.predictedRTT),
		ShortRTTP50Ms:          round2(adaptive.shortP50),
		ShortRTTP95Ms:          round2(max(adaptive.shortP50, adaptive.shortP95)),
		ShortSampleCount:       adaptive.shortSamples,
		RTTEWMAms:              round2(rttEWMA),
		DistinctPrefixCount:    distinctPrefixes,
		GeoBaseRTTMs:           round2(geoBaseRTTMs),
		GeoAccuracyKm:          round2(geoAccuracyKm),
		GeoSource:              geoSource,
		GeoConfidence:          round4(geoConfidence),
		MeasurementSource:      measurementSource,
		QualityScore:           round2(qualityScore),
		Confidence:             round4(confidence),
		QualityState:           adaptive.qualityState,
		ConsecutiveGoodWindows: adaptive.consecutiveGoodWindows,
		DataSource:             networkquality.QualityMatrixDataSourceMeasured,
		LastObservedAt:         lastObservedAt,
	}
}

func resolveBaselineSampleInfo(acc *pairAccum, measurementSource string, totalSamples int, baselineRTT, tcpP95 float64) (samples int, p95 float64) {
	switch measurementSource {
	case networkquality.SourceTCPPassive:
		return acc.tcpSamples, tcpP95
	case networkquality.SourceTCPActive:
		return acc.tcpActiveSamples, baselineRTT
	case networkquality.SourceICMPActive:
		return acc.icmpActiveSamples, baselineRTT
	case networkquality.SourceTraceroute:
		return acc.traceSamples, baselineRTT
	default:
		return totalSamples, baselineRTT
	}
}

func computeGeoBaselineForRow(acc *pairAccum, node cpnode.OpenFlareNode) (baseRTTMs, accuracyKm float64, geoSource string, geoConfidence float64) {
	geoSource = acc.geoSource
	if acc.geoAccWeight > 0 {
		accuracyKm = acc.geoAccSum / acc.geoAccWeight
	}
	if node.GeoLatitude == nil || node.GeoLongitude == nil {
		return 0, accuracyKm, geoSource, 0
	}
	cLat, cLon, ok := acc.centroid.Result()
	if !ok {
		return 0, accuracyKm, geoSource, 0
	}
	distKm := pkgnetintel.DistanceKm(*node.GeoLatitude, *node.GeoLongitude, cLat, cLon)
	baseRTTMs = pkgnetintel.GeoBaseRTTMs(distKm)
	nodeGeoSource := resolveNodeGeoSource(node)
	nodeConf := pkgnetintel.GeoLocationConfidence(nodeGeoSource, defaultCityAccuracyKm)
	effectiveGeoSource := strings.TrimSpace(geoSource)
	if effectiveGeoSource == "" || strings.EqualFold(effectiveGeoSource, pkgnetintel.GeoSourceUnknown) {
		effectiveGeoSource = pkgnetintel.GeoSourceCountry
	}
	clientConf := pkgnetintel.GeoLocationConfidence(effectiveGeoSource, accuracyKm)
	return baseRTTMs, accuracyKm, geoSource, math.Min(nodeConf, clientConf)
}

func resolveNodeGeoSource(node cpnode.OpenFlareNode) string {
	if s := strings.TrimSpace(node.GeoSource); s != "" && !strings.EqualFold(s, pkgnetintel.GeoSourceUnknown) {
		return s
	}
	if node.GeoManualOverride {
		return pkgnetintel.GeoSourceManual
	}
	return pkgnetintel.GeoSourceCountry
}

func resolveSourceRTTAndLoss(hist *WeightedLogHistogram64, legP50Sum, legWeight, lossSum, weightSum float64) (float64, float64) {
	var p50, loss float64
	if hist != nil && hist.TotalWeight > 0 {
		p50 = hist.Quantile(percentileMedian)
	} else if legWeight > 0 {
		p50 = legP50Sum / legWeight
	}
	if weightSum > 0 {
		loss = lossSum / weightSum
	}
	return p50, loss
}

func filterChangedMatrixRows(
	rows []*networkquality.OpenFlareNetworkQualityMatrix,
	prevByKey map[matrixGroupKey]*networkquality.OpenFlareNetworkQualityMatrix,
) []*networkquality.OpenFlareNetworkQualityMatrix {
	if len(rows) == 0 {
		return nil
	}
	changed := make([]*networkquality.OpenFlareNetworkQualityMatrix, 0, len(rows))
	for _, row := range rows {
		if row == nil || strings.TrimSpace(row.NodeID) == "" || row.ClientASN == 0 {
			continue
		}
		prev := prevByKey[matrixGroupKeyForRow(row)]
		if matrixRowBusinessEqual(row, prev) {
			continue
		}
		changed = append(changed, row)
	}
	return changed
}

func matrixRowBusinessEqual(next, prev *networkquality.OpenFlareNetworkQualityMatrix) bool {
	if next == nil || prev == nil {
		return next == nil && prev == nil
	}
	return matrixRowIdentityAndMetaEqual(next, prev) &&
		matrixRowTCPEqual(next, prev) &&
		matrixRowProbeTraceEqual(next, prev) &&
		matrixRowScoreAndAdaptiveEqual(next, prev)
}

func matrixRowIdentityAndMetaEqual(a, b *networkquality.OpenFlareNetworkQualityMatrix) bool {
	return a.NodeASN == b.NodeASN &&
		normalizeMatrixStatsVersion(a.StatsVersion) == normalizeMatrixStatsVersion(b.StatsVersion) &&
		strings.TrimSpace(a.ClientASNName) == strings.TrimSpace(b.ClientASNName) &&
		normalizeMatrixTracePath(a.TraceASPath) == normalizeMatrixTracePath(b.TraceASPath) &&
		a.GeoSource == b.GeoSource &&
		a.MeasurementSource == b.MeasurementSource &&
		normalizeMatrixQualityState(a.QualityState) == normalizeMatrixQualityState(b.QualityState) &&
		a.ConsecutiveGoodWindows == b.ConsecutiveGoodWindows &&
		normalizeMatrixDataSource(a.DataSource) == normalizeMatrixDataSource(b.DataSource) &&
		a.ProbeProto == b.ProbeProto
}

func matrixRowTCPEqual(a, b *networkquality.OpenFlareNetworkQualityMatrix) bool {
	return almostEqualFloat(a.TCPRTTP50Ms, b.TCPRTTP50Ms) &&
		almostEqualFloat(a.TCPRTTP95Ms, b.TCPRTTP95Ms) &&
		almostEqualFloat(a.TCPMinRTTMs, b.TCPMinRTTMs) &&
		almostEqualFloat(a.TCPRetransRate, b.TCPRetransRate) &&
		a.TCPSampleCount == b.TCPSampleCount &&
		equalOptionalTime(a.TCPLastSeenAt, b.TCPLastSeenAt)
}

func matrixRowProbeTraceEqual(a, b *networkquality.OpenFlareNetworkQualityMatrix) bool {
	return almostEqualFloat(a.ProbeRTTP50Ms, b.ProbeRTTP50Ms) &&
		almostEqualFloat(a.ProbeLossRate, b.ProbeLossRate) &&
		a.ProbeSampleCount == b.ProbeSampleCount &&
		equalOptionalTime(a.ProbeLastSeenAt, b.ProbeLastSeenAt) &&
		almostEqualFloat(a.TraceRTTP50Ms, b.TraceRTTP50Ms) &&
		almostEqualFloat(a.TraceLossRate, b.TraceLossRate) &&
		a.TraceHopCount == b.TraceHopCount &&
		a.TraceSampleCount == b.TraceSampleCount &&
		equalOptionalTime(a.TraceLastSeenAt, b.TraceLastSeenAt)
}

func matrixRowScoreAndAdaptiveEqual(a, b *networkquality.OpenFlareNetworkQualityMatrix) bool {
	return almostEqualFloat(a.EffectiveRTTMs, b.EffectiveRTTMs) &&
		almostEqualFloat(a.ObservedRTTMs, b.ObservedRTTMs) &&
		almostEqualFloat(a.PredictedRTTMs, b.PredictedRTTMs) &&
		almostEqualFloat(a.ShortRTTP50Ms, b.ShortRTTP50Ms) &&
		almostEqualFloat(a.ShortRTTP95Ms, b.ShortRTTP95Ms) &&
		a.ShortSampleCount == b.ShortSampleCount &&
		almostEqualFloat(a.RTTEWMAms, b.RTTEWMAms) &&
		a.DistinctPrefixCount == b.DistinctPrefixCount &&
		almostEqualFloat(a.GeoBaseRTTMs, b.GeoBaseRTTMs) &&
		almostEqualFloat(a.GeoAccuracyKm, b.GeoAccuracyKm) &&
		almostEqualFloat(a.GeoConfidence, b.GeoConfidence) &&
		almostEqualFloat(a.QualityScore, b.QualityScore) &&
		almostEqualFloat(a.Confidence, b.Confidence) &&
		almostEqualFloat(a.ExplorePriority, b.ExplorePriority) &&
		equalOptionalTime(a.LastObservedAt, b.LastObservedAt)
}

func almostEqualFloat(a, b float64) bool {
	return math.Abs(a-b) <= floatEqualityEpsilon
}

func equalOptionalTime(a, b *time.Time) bool {
	aEmpty := a == nil || a.IsZero()
	bEmpty := b == nil || b.IsZero()
	if aEmpty || bEmpty {
		return aEmpty && bEmpty
	}
	return a.UTC().Truncate(time.Microsecond).Equal(b.UTC().Truncate(time.Microsecond))
}

func normalizeMatrixStatsVersion(v int) int {
	if v <= 0 {
		return networkquality.StatsVersionHist64
	}
	return v
}

func normalizeMatrixTracePath(s string) string {
	if strings.TrimSpace(s) == "" {
		return "[]"
	}
	return s
}

func normalizeMatrixDataSource(s string) string {
	if strings.TrimSpace(s) == "" {
		return networkquality.QualityMatrixDataSourceMeasured
	}
	return s
}

func normalizeMatrixQualityState(s string) string {
	if strings.TrimSpace(s) == "" {
		return networkquality.QualityStateHealthy
	}
	return s
}

func latestTimePtr(candidates ...*time.Time) *time.Time {
	var best *time.Time
	for _, c := range candidates {
		if c == nil || c.IsZero() {
			continue
		}
		if best == nil || c.After(*best) {
			t := *c
			best = &t
		}
	}
	return best
}

func latestTracePaths(traces []*networkquality.OpenFlareTracerouteRecord) map[tracePathKey]string {
	out := make(map[tracePathKey]string)
	for _, tr := range traces {
		if tr == nil || tr.NodeID == "" || tr.TargetASN == 0 {
			continue
		}
		if strings.TrimSpace(tr.ASPathJSON) == "" || tr.ASPathJSON == "[]" {
			continue
		}
		country := strings.ToUpper(strings.TrimSpace(tr.TargetCountry))
		region := pkgnetintel.FormatSubdivisionCode(country, tr.TargetRegion)
		ipFamily := strings.ToLower(strings.TrimSpace(tr.IPFamily))
		if ipFamily == "" {
			ipFamily = pkgnetintel.DetectIPFamily(tr.ResolvedIP)
		}
		if ipFamily == "" {
			ipFamily = pkgnetintel.IPFamilyUnknown
		}

		// Populate region-specific key when applicable, plus country-level key for aggregation fallback.
		if region != "" {
			regKey := tracePathKey{
				nodeID:        tr.NodeID,
				targetASN:     tr.TargetASN,
				targetCountry: country,
				targetRegion:  region,
				ipFamily:      ipFamily,
			}
			if _, exists := out[regKey]; !exists {
				out[regKey] = tr.ASPathJSON
			}
		}
		countryKey := tracePathKey{
			nodeID:        tr.NodeID,
			targetASN:     tr.TargetASN,
			targetCountry: country,
			targetRegion:  "",
			ipFamily:      ipFamily,
		}
		if _, exists := out[countryKey]; !exists {
			out[countryKey] = tr.ASPathJSON
		}
	}
	return out
}

func encodeUint32SliceJSON(values []uint32) string {
	if len(values) == 0 {
		return "[]"
	}
	b, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(b)
}
