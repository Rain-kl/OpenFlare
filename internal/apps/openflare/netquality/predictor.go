// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"

	"github.com/Rain-kl/OpenFlare/pkg/cache/ram"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

const (
	// PredictionMethodExactRegion indicates a direct match at (node, asn, country, region, ip_family).
	PredictionMethodExactRegion = "exact_region"
	// PredictionMethodCountryRollup indicates a direct fallback to country-level aggregation.
	PredictionMethodCountryRollup = "country_rollup"
	// PredictionMethodInferredUpstream indicates similarity-weighted residual transfer on the same node.
	PredictionMethodInferredUpstream = "inferred_upstream"
	// PredictionMethodSimilarNode indicates cold-start fallback to a same-owner sibling node nearby with matching ASN/region.
	PredictionMethodSimilarNode = "similar_node"
	// PredictionMethodGeoPrior indicates pure geographic propagation baseline prior.
	PredictionMethodGeoPrior = "geo_prior"

	// Internal cold-start constants (kept internal until automated calibration overrides).
	geoPriorDetourFactor = 1.35
	geoPriorAddBaseMs    = 8.0
	unknownGeoPriorMs    = 120.0

	directMatchMaxAge        = 24 * time.Hour
	directFreshBypassAge     = 2 * time.Hour
	directRegionMinSamples   = 3
	directCountryMinSample   = 2
	stalePassiveAge          = 12 * time.Hour
	stalePassiveMinSamples   = 3
	freshProbeMaxAge         = 2 * time.Hour
	freshProbeMinSamples     = 3
	directDefaultConfidence  = 0.50
	directCountryDecayFactor = 0.90

	inferredMaxCandidateAge   = 48 * time.Hour
	inferredMinTotalWeight    = 0.12
	inferredShrinkageLambda   = 1.20
	inferredBaseConfidence    = 0.25
	inferredConfWeightSpan    = 0.45
	inferredDispersionScaleMs = 40.0
	inferredMinConfidence     = 0.15
	inferredMaxConfidence     = 0.72
	inferredP95SpreadWeight   = 0.50
	negativeResidualGeoFactor = 0.45
	unknownNetSimWeight       = 0.25
	netSimBaseWeight          = 0.25
	netSimSpanWeight          = 0.75
	crossFamilyWeight         = 0.65
	candidateFreshHalfLifeH   = 12.0
	candidateMinQualityW      = 0.15

	geoWeightSameRegion   = 1.0
	geoWeightSameCountry  = 0.85
	geoWeightRegional     = 0.35
	geoWeightCrossRegion  = 0.15
	siblingMaxDistanceKm  = 50.0
	siblingSameASNW       = 0.55
	siblingConfMultiplier = 0.65
	siblingMaxSparseRows  = 2

	geoPriorMaxConfidence  = 0.25
	geoPriorUnknownConf    = 0.05
	geoPriorConfScale      = 0.18
	geoPriorMinConfFloor   = 0.25
	geoPriorP95Multiplier  = 1.25
	minPredictedRTTMs      = 1.0
	qualityDispersionShare = 0.25

	predictionCacheMaxSize    = 4096
	predictionCacheTTL        = 5 * time.Minute
	predictionCacheCoordScale = 5.0
	minCalibratedSamples      = 10
	calibrationDecileCount    = 10.0
	calibrationMaxConfClamped = 0.99
	calibrationP80Quantile    = 0.80
	calibrationMethodWide     = -1
	quartileLower             = 0.25
	quartileMedian            = 0.50
	quartileUpper             = 0.75
	topologyEdgeQueryLimit    = 10000
)

// PredictQuery specifies a client network target to evaluate against an edge node.
type PredictQuery struct {
	NodeID        string
	ClientASN     uint32
	ClientCountry string
	ClientRegion  string
	IPFamily      string
	ClientLat     *float64
	ClientLon     *float64
	GeoAccuracyKm float64
	GeoSource     string
	AnycastStatus string
}

// PredictionResult represents a unified, source-disambiguated latency prediction.
type PredictionResult struct {
	RTTMs                 float64    `json:"rtt_ms"`
	ObservedRTTMs         float64    `json:"observed_rtt_ms,omitempty"`
	PredictedRTTMs        float64    `json:"predicted_rtt_ms,omitempty"`
	RTTP95Ms              float64    `json:"rtt_p95_ms"`
	P95Weight             float64    `json:"p95_weight,omitempty"`
	CandidateDispersionMs float64    `json:"candidate_dispersion_ms"`
	LossRate              float64    `json:"loss_rate,omitempty"`
	ErrorMs               *float64   `json:"error_ms,omitempty"`
	Confidence            float64    `json:"confidence"`
	QualityState          string     `json:"quality_state,omitempty"`
	ExplorePriority       float64    `json:"explore_priority,omitempty"`
	MeasurementSource     string     `json:"measurement_source"`
	PredictionMethod      string     `json:"prediction_method"`
	GeoBaseRTTMs          float64    `json:"geo_base_rtt_ms"`
	GeoBaseKnown          bool       `json:"geo_base_known,omitempty"`
	SampleCount           uint64     `json:"sample_count"`
	DistinctPrefixes      uint32     `json:"distinct_prefixes"`
	LastObservedAt        *time.Time `json:"last_observed_at,omitempty"`
	AnycastIsolated       bool       `json:"anycast_isolated,omitempty"`
}

// CalibrationObservation pairs a predicted result against an observed ground-truth RTT.
type CalibrationObservation struct {
	Method      string
	Confidence  float64
	PredictedMs float64
	ActualMs    float64
}

// CalibrationBucket holds calibrated holdout prediction error statistics for one (method, confBin) slice.
type CalibrationBucket struct {
	Method      string
	ConfBin     int
	MAE         float64
	P80ErrorMs  float64
	SampleCount int
}

// ErrorCalibration stores empirically calibrated prediction error bounds keyed by prediction method and confidence decile.
type ErrorCalibration struct {
	Buckets map[string]CalibrationBucket
}

// BuildErrorCalibration derives calibrated MAE and P80 error tables from holdout observations.
func BuildErrorCalibration(observations []CalibrationObservation) *ErrorCalibration {
	if len(observations) == 0 {
		return nil
	}
	byKey := make(map[string][]float64)
	for _, obs := range observations {
		if obs.ActualMs <= 0 || obs.PredictedMs <= 0 {
			continue
		}
		absErr := math.Abs(obs.ActualMs - obs.PredictedMs)
		binKey := calibrationKey(obs.Method, calibrationConfBin(obs.Confidence))
		wideKey := calibrationKey(obs.Method, calibrationMethodWide)
		byKey[binKey] = append(byKey[binKey], absErr)
		byKey[wideKey] = append(byKey[wideKey], absErr)
	}
	buckets := make(map[string]CalibrationBucket, len(byKey))
	for k, errs := range byKey {
		if len(errs) < minCalibratedSamples {
			continue
		}
		sort.Float64s(errs)
		var sum float64
		for _, e := range errs {
			sum += e
		}
		p80Idx := min(len(errs)-1, int(math.Floor(calibrationP80Quantile*float64(len(errs)-1))))
		method, bin := parseCalibrationKey(k)
		buckets[k] = CalibrationBucket{
			Method:      method,
			ConfBin:     bin,
			MAE:         round2(sum / float64(len(errs))),
			P80ErrorMs:  round2(errs[p80Idx]),
			SampleCount: len(errs),
		}
	}
	if len(buckets) == 0 {
		return nil
	}
	return &ErrorCalibration{Buckets: buckets}
}

// Lookup returns the calibrated error estimate in ms when calibration data for (method, confidence) is sufficient.
func (c *ErrorCalibration) Lookup(method string, confidence float64) *float64 {
	if c == nil || len(c.Buckets) == 0 {
		return nil
	}
	bin := calibrationConfBin(confidence)
	if b, ok := c.Buckets[calibrationKey(method, bin)]; ok && b.SampleCount >= minCalibratedSamples {
		val := round2(b.P80ErrorMs)
		return &val
	}
	if b, ok := c.Buckets[calibrationKey(method, calibrationMethodWide)]; ok && b.SampleCount >= minCalibratedSamples {
		val := round2(b.P80ErrorMs)
		return &val
	}
	return nil
}

func calibrationConfBin(confidence float64) int {
	return int(math.Floor(math.Max(0, math.Min(calibrationMaxConfClamped, confidence)) * calibrationDecileCount))
}

func calibrationKey(method string, bin int) string {
	return fmt.Sprintf("%s:%d", method, bin)
}

func parseCalibrationKey(key string) (string, int) {
	idx := strings.LastIndex(key, ":")
	if idx < 0 {
		return key, calibrationMethodWide
	}
	var bin int
	if _, err := fmt.Sscanf(key[idx+1:], "%d", &bin); err != nil {
		return key[:idx], calibrationMethodWide
	}
	return key[:idx], bin
}

type predictionCacheKey struct {
	generation    uint64
	nodeID        string
	clientASN     uint32
	clientCountry string
	clientRegion  string
	ipFamily      string
	hasCoords     bool
	latBucket     int
	lonBucket     int
	geoSource     string
}

func buildPredictionCacheKey(generation uint64, q PredictQuery) predictionCacheKey {
	ck := predictionCacheKey{
		generation:    generation,
		nodeID:        q.NodeID,
		clientASN:     q.ClientASN,
		clientCountry: q.ClientCountry,
		clientRegion:  q.ClientRegion,
		ipFamily:      q.IPFamily,
	}
	if q.ClientLat != nil && q.ClientLon != nil && isValidCoord(*q.ClientLat, *q.ClientLon) {
		ck.hasCoords = true
		ck.latBucket = int(math.Round(*q.ClientLat * predictionCacheCoordScale))
		ck.lonBucket = int(math.Round(*q.ClientLon * predictionCacheCoordScale))
		ck.geoSource = strings.ToLower(strings.TrimSpace(q.GeoSource))
	}
	return ck
}

func isValidCoord(lat, lon float64) bool {
	return !math.IsNaN(lat) && !math.IsInf(lat, 0) && !math.IsNaN(lon) && !math.IsInf(lon, 0)
}

func hasKnownRowGeoBase(row *networkquality.OpenFlareNetworkQualityMatrix) bool {
	if row == nil || row.GeoBaseRTTMs < 0 {
		return false
	}
	return row.GeoBaseRTTMs > 0 || row.GeoConfidence > 0
}

type cachedPrediction struct {
	result    PredictionResult
	expiresAt time.Time
}

var (
	predictionCache = ram.MustNew[predictionCacheKey, cachedPrediction](ram.Options{
		MaximumSize: predictionCacheMaxSize,
	})
	calibrationMu            sync.RWMutex
	activeCalibration        *ErrorCalibration
	predictorCacheGeneration atomic.Uint64
)

// SetErrorCalibration installs an empirically calibrated error table (intended for evaluation/startup calibration).
func SetErrorCalibration(cal *ErrorCalibration) {
	calibrationMu.Lock()
	activeCalibration = cal
	calibrationMu.Unlock()
	ResetPredictorCacheForTest()
}

func currentErrorCalibration() *ErrorCalibration {
	calibrationMu.RLock()
	cal := activeCalibration
	calibrationMu.RUnlock()
	return cal
}

// ResetPredictorCacheForTest clears the bounded TTL prediction cache.
func ResetPredictorCacheForTest() {
	predictionCache.InvalidateAll()
}

// Predictor evaluates node-to-network latency using the 5-level measured + residual similarity pipeline.
type Predictor struct {
	now          time.Time
	liveClock    bool
	nodes        map[string]cpnode.OpenFlareNode
	nodeProfiles map[string]NodeNetworkProfile
	rowsByNode   map[string][]*networkquality.OpenFlareNetworkQualityMatrix
	exactIndex   map[matrixGroupKey]*networkquality.OpenFlareNetworkQualityMatrix
	observedAdj  map[uint32][]uint32
	asProfilesMu sync.RWMutex
	asProfiles   map[uint32]pkgnetintel.ASUpstreamProfile
	calibration  *ErrorCalibration
	useCache     bool
	generation   uint64
	cacheGen     uint64
}

func (p *Predictor) currentTime() time.Time {
	if p != nil && p.liveClock {
		return time.Now().UTC()
	}
	return p.now
}

// NewPredictor constructs a Predictor over an in-memory snapshot of measured matrix rows, nodes, and topology edges.
func NewPredictor(
	now time.Time,
	nodes []cpnode.OpenFlareNode,
	measuredRows []*networkquality.OpenFlareNetworkQualityMatrix,
	observedAdj map[uint32][]uint32,
	calibration *ErrorCalibration,
) *Predictor {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nodeMap := make(map[string]cpnode.OpenFlareNode, len(nodes))
	profiles := make(map[string]NodeNetworkProfile, len(nodes))
	for i := range nodes {
		n := nodes[i]
		if n.ASN == 0 && strings.TrimSpace(n.IP) != "" {
			netintel.EnrichNodeASN(&n)
		}
		nodeMap[n.NodeID] = n
		profiles[n.NodeID] = BuildNodeNetworkProfile(n, observedAdj)
	}

	rowsByNode := make(map[string][]*networkquality.OpenFlareNetworkQualityMatrix)
	exactIndex := make(map[matrixGroupKey]*networkquality.OpenFlareNetworkQualityMatrix, len(measuredRows))
	for _, r := range measuredRows {
		if r == nil || r.NodeID == "" || r.ClientASN == 0 || r.DataSource != networkquality.QualityMatrixDataSourceMeasured {
			continue
		}
		rowsByNode[r.NodeID] = append(rowsByNode[r.NodeID], r)
		key := matrixGroupKey{
			nodeID:           r.NodeID,
			clientASN:        r.ClientASN,
			clientCountry:    strings.ToUpper(strings.TrimSpace(r.ClientCountry)),
			clientRegion:     strings.ToUpper(strings.TrimSpace(r.ClientRegion)),
			ipFamily:         normalizePredictorIPFamily(r.IPFamily),
			aggregationLevel: normalizePredictorAggLevel(r.AggregationLevel),
		}
		exactIndex[key] = r
	}

	gen := CurrentRollupGeneration()
	return &Predictor{
		now:          now.UTC(),
		nodes:        nodeMap,
		nodeProfiles: profiles,
		rowsByNode:   rowsByNode,
		exactIndex:   exactIndex,
		observedAdj:  observedAdj,
		asProfiles:   make(map[uint32]pkgnetintel.ASUpstreamProfile),
		calibration:  calibration,
		generation:   gen,
		cacheGen:     gen,
	}
}

// LoadLivePredictor builds a Predictor backed by current DB state and enables prediction_cache.
func LoadLivePredictor(ctx context.Context) (*Predictor, error) {
	nodes, measured, err := loadQualityInputs(ctx)
	if err != nil {
		return nil, err
	}
	return newLivePredictor(ctx, nodes, measured), nil
}

func loadQualityInputs(ctx context.Context) ([]cpnode.OpenFlareNode, []*networkquality.OpenFlareNetworkQualityMatrix, error) {
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	measured, err := networkquality.ListOpenFlareNetworkQualityMatrixMeasured(ctx)
	return nodes, measured, err
}

func newLivePredictor(ctx context.Context, nodes []cpnode.OpenFlareNode, measured []*networkquality.OpenFlareNetworkQualityMatrix) *Predictor {
	edges, err := networkquality.ListOpenFlareASTopologyEdges(ctx, topologyEdgeQueryLimit)
	if err != nil {
		logger.WarnF(ctx, "[NetQuality] list AS topology edges warning: %v", err)
	}
	adj := buildObservedAdjacency(edges)
	return newLivePredictorWithAdj(nodes, measured, adj)
}

func newLivePredictorWithAdj(nodes []cpnode.OpenFlareNode, measured []*networkquality.OpenFlareNetworkQualityMatrix, adj map[uint32][]uint32) *Predictor {
	p := NewPredictor(time.Now().UTC(), nodes, measured, adj, currentErrorCalibration())
	p.liveClock = true
	p.useCache = true
	p.cacheGen = predictorCacheGeneration.Add(1)
	return p
}

func buildObservedAdjacency(edges []*networkquality.OpenFlareASTopologyEdge) map[uint32][]uint32 {
	adj := make(map[uint32][]uint32)
	for _, e := range edges {
		if e == nil || e.SrcASN == 0 || e.DstASN == 0 || e.SrcASN == e.DstASN {
			continue
		}
		adj[e.SrcASN] = append(adj[e.SrcASN], e.DstASN)
		adj[e.DstASN] = append(adj[e.DstASN], e.SrcASN)
	}
	return adj
}

// Predict estimates latency from query.NodeID to the queried client network using levels 1..5.
func (p *Predictor) Predict(query PredictQuery) PredictionResult {
	norm := p.normalizeQuery(query)
	if norm.NodeID == "" {
		return PredictionResult{
			RTTMs:             unknownGeoPriorMs,
			Confidence:        geoPriorUnknownConf,
			MeasurementSource: networkquality.MeasurementSourceNone,
			PredictionMethod:  PredictionMethodGeoPrior,
		}
	}

	if p.useCache && norm.AnycastStatus != pkgnetintel.AnycastStatusConfirmed {
		ck := buildPredictionCacheKey(p.cacheGen, norm)
		nowClock := time.Now().UTC()
		if cached, ok := predictionCache.GetIfPresent(ck); ok && nowClock.Before(cached.expiresAt) {
			return cached.result
		}
		res := p.predictUncached(norm, true)
		predictionCache.Set(ck, cachedPrediction{result: res, expiresAt: nowClock.Add(predictionCacheTTL)})
		return res
	}
	return p.predictUncached(norm, true)
}

func (p *Predictor) predictUncached(q PredictQuery, allowSibling bool) PredictionResult {
	targetGeoBase, geoConf, geoKnown := p.computeTargetGeoBase(q)

	// Level 1: exact (node_id, client_asn, client_country, client_region, ip_family, 'region')
	if q.ClientASN > 0 && q.ClientRegion != "" {
		if row := p.lookupDirectRow(q.NodeID, q.ClientASN, q.ClientCountry, q.ClientRegion, q.IPFamily, networkquality.QualityAggregationLevelRegion); row != nil {
			if res, ok := p.buildDirectPrediction(row, targetGeoBase, geoKnown, PredictionMethodExactRegion, directRegionMinSamples); ok {
				return p.attachError(res)
			}
		}
	}

	// Level 2: country-level aggregate (node_id, client_asn, client_country, "", ip_family, 'country')
	if q.ClientASN > 0 {
		if row := p.lookupDirectRow(q.NodeID, q.ClientASN, q.ClientCountry, "", q.IPFamily, networkquality.QualityAggregationLevelCountry); row != nil {
			if res, ok := p.buildDirectPrediction(row, targetGeoBase, geoKnown, PredictionMethodCountryRollup, directCountryMinSample); ok {
				return p.attachError(res)
			}
		}
	}

	// Level 3: same-node similar network residual transfer
	if res, ok := p.predictInferredUpstream(q, targetGeoBase, geoKnown); ok {
		return p.attachError(res)
	}

	// Level 4: sibling node cold-start reference (only when current node has sparse measurements)
	if allowSibling && len(p.rowsByNode[q.NodeID]) <= siblingMaxSparseRows {
		if res, ok := p.predictFromSimilarNode(q, targetGeoBase, geoKnown); ok {
			return p.attachError(res)
		}
	}

	// Level 5: geographic propagation baseline prior
	return p.attachError(buildGeoPriorPrediction(targetGeoBase, geoConf, geoKnown, q.AnycastStatus == pkgnetintel.AnycastStatusConfirmed))
}

func (p *Predictor) normalizeQuery(q PredictQuery) PredictQuery {
	q.NodeID = strings.TrimSpace(q.NodeID)
	q.ClientCountry = strings.ToUpper(strings.TrimSpace(q.ClientCountry))
	q.ClientRegion = pkgnetintel.NormalizeMatrixRegion(q.ClientCountry, q.ClientRegion)
	q.IPFamily = normalizePredictorIPFamily(q.IPFamily)
	if q.ClientCountry == "" && q.ClientASN > 0 {
		if info := netintel.LookupASN(q.ClientASN); info != nil {
			q.ClientCountry = strings.ToUpper(strings.TrimSpace(info.Country))
		}
	}
	return q
}

func (p *Predictor) lookupDirectRow(nodeID string, asn uint32, country, region, ipFamily, level string) *networkquality.OpenFlareNetworkQualityMatrix {
	key := matrixGroupKey{
		nodeID:           nodeID,
		clientASN:        asn,
		clientCountry:    country,
		clientRegion:     region,
		ipFamily:         ipFamily,
		aggregationLevel: level,
	}
	if row := p.exactIndex[key]; row != nil {
		return row
	}
	if ipFamily != pkgnetintel.IPFamilyUnknown {
		key.ipFamily = pkgnetintel.IPFamilyUnknown
		return p.exactIndex[key]
	}
	return nil
}

func (p *Predictor) buildDirectPrediction(
	row *networkquality.OpenFlareNetworkQualityMatrix,
	targetGeoBase float64,
	geoKnown bool,
	method string,
	minSamples int,
) (PredictionResult, bool) {
	rttMs, p95Ms, src, sampleCnt, obsAt := p.selectDirectSource(row)
	if rttMs <= 0 || obsAt == nil {
		return PredictionResult{}, false
	}
	age := max(time.Duration(0), p.currentTime().Sub(*obsAt))
	if age > directMatchMaxAge {
		return PredictionResult{}, false
	}
	if minSamples > 0 && sampleCnt < uint64(minSamples) && age > directFreshBypassAge {
		return PredictionResult{}, false
	}

	geoBase := row.GeoBaseRTTMs
	geoBaseKnown := hasKnownRowGeoBase(row)
	if geoKnown {
		geoBase = targetGeoBase
		geoBaseKnown = true
	}
	conf := row.Confidence
	if conf <= 0 {
		conf = directDefaultConfidence
	}
	conf *= ageFreshnessFactor(age)
	if method == PredictionMethodCountryRollup {
		conf *= directCountryDecayFactor
	}
	if row.StatsVersion < networkquality.StatsVersionHist64 {
		conf = math.Min(conf, legacyMaxConfidence)
	}

	obsRTT := row.ObservedRTTMs
	if obsRTT <= 0 {
		obsRTT = rttMs
	}
	predRTT := row.PredictedRTTMs
	if predRTT <= 0 {
		predRTT = rttMs
	}
	state := strings.TrimSpace(row.QualityState)
	if state == "" {
		state = networkquality.QualityStateHealthy
	}
	if age > qualityStaleAge {
		state = networkquality.QualityStateStale
	}
	var p95Weight float64
	if src == networkquality.SourceTCPPassive {
		p95Weight = computeDynamicP95Weight(int(sampleCnt), row.DistinctPrefixCount) //nolint:gosec // bounded sample count
	}

	return PredictionResult{
		RTTMs:             round2(rttMs),
		ObservedRTTMs:     round2(obsRTT),
		PredictedRTTMs:    round2(predRTT),
		RTTP95Ms:          round2(max(rttMs, p95Ms)),
		P95Weight:         p95Weight,
		LossRate:          round4(selectDirectLossRate(row, src)),
		Confidence:        round4(math.Max(minSampleConfidence, math.Min(maxSampleConfidence, conf))),
		QualityState:      state,
		ExplorePriority:   round4(clampUnit(row.ExplorePriority, exploreMinPriority, exploreMaxPriority)),
		MeasurementSource: src,
		PredictionMethod:  method,
		GeoBaseRTTMs:      round2(geoBase),
		GeoBaseKnown:      geoBaseKnown,
		SampleCount:       sampleCnt,
		DistinctPrefixes:  uint32(max(0, row.DistinctPrefixCount)), //nolint:gosec // clamped >= 0
		LastObservedAt:    obsAt,
	}, true
}

func selectDirectLossRate(row *networkquality.OpenFlareNetworkQualityMatrix, src string) float64 {
	if row == nil {
		return 0
	}
	var loss float64
	switch src {
	case networkquality.SourceTCPPassive:
		loss = row.TCPRetransRate
	case networkquality.SourceTCPActive, networkquality.SourceICMPActive:
		loss = row.ProbeLossRate
	case networkquality.SourceTraceroute:
		loss = row.TraceLossRate
	default:
		loss = max(row.ProbeLossRate, max(row.TraceLossRate, row.TCPRetransRate))
	}
	if loss < 0 || math.IsNaN(loss) || math.IsInf(loss, 0) {
		return 0
	}
	if loss > 1 {
		return 1
	}
	return loss
}

func (p *Predictor) selectDirectSource(row *networkquality.OpenFlareNetworkQualityMatrix) (rttMs, p95Ms float64, source string, samples uint64, obsAt *time.Time) {
	tcpFreshOK := row.TCPRTTP50Ms > 0 && row.TCPLastSeenAt != nil
	probeFreshOK := row.ProbeRTTP50Ms > 0 && row.ProbeLastSeenAt != nil

	if tcpFreshOK && probeFreshOK {
		now := p.currentTime()
		tcpAge := now.Sub(*row.TCPLastSeenAt)
		probeAge := now.Sub(*row.ProbeLastSeenAt)
		if tcpAge > stalePassiveAge && row.TCPSampleCount < stalePassiveMinSamples &&
			probeAge <= freshProbeMaxAge && row.ProbeSampleCount >= freshProbeMinSamples {
			return row.ProbeRTTP50Ms, row.ProbeRTTP50Ms, activeSourceName(row.ProbeProto), uint64(row.ProbeSampleCount), row.ProbeLastSeenAt //nolint:gosec // > 0
		}
	}

	if tcpFreshOK {
		rtt, p95, samples := selectDirectTCPMetrics(row)
		return rtt, p95, networkquality.SourceTCPPassive, samples, row.TCPLastSeenAt
	}
	if probeFreshOK {
		rtt := row.ProbeRTTP50Ms
		if row.EffectiveRTTMs > 0 && row.MeasurementSource == activeSourceName(row.ProbeProto) {
			rtt = row.EffectiveRTTMs
		}
		return rtt, rtt, activeSourceName(row.ProbeProto), uint64(max(1, row.ProbeSampleCount)), row.ProbeLastSeenAt //nolint:gosec // >= 1
	}
	if row.EffectiveRTTMs > 0 {
		obs := row.LastObservedAt
		if obs == nil {
			t := row.UpdatedAt
			obs = &t
		}
		cnt := uint64(max(1, row.TCPSampleCount+row.ProbeSampleCount+row.TraceSampleCount)) //nolint:gosec // >= 1
		return row.EffectiveRTTMs, row.EffectiveRTTMs, row.MeasurementSource, cnt, obs
	}
	return 0, 0, networkquality.MeasurementSourceNone, 0, nil
}

func selectDirectTCPMetrics(row *networkquality.OpenFlareNetworkQualityMatrix) (rtt, p95 float64, samples uint64) {
	rtt = row.TCPRTTP50Ms
	if row.EffectiveRTTMs > 0 && (row.MeasurementSource == "" || row.MeasurementSource == networkquality.SourceTCPPassive) {
		rtt = row.EffectiveRTTMs
	}
	p95 = row.TCPRTTP95Ms
	if row.ShortRTTP95Ms > 0 && row.ShortSampleCount >= p95MinSamples {
		p95 = row.ShortRTTP95Ms
	}
	if p95 < rtt {
		p95 = rtt
	}
	sampleCnt := row.TCPSampleCount
	if row.ShortSampleCount > 0 && row.EffectiveRTTMs > 0 && row.QualityState == networkquality.QualityStateDegraded {
		sampleCnt = row.ShortSampleCount
	}
	return rtt, p95, uint64(max(1, sampleCnt)) //nolint:gosec // >= 1
}

func activeSourceName(proto string) string {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case probeProtoTCP:
		return networkquality.SourceTCPActive
	case probeProtoICMP:
		return networkquality.SourceICMPActive
	case networkquality.SourceTraceroute:
		return networkquality.SourceTraceroute
	default:
		return networkquality.SourceICMPActive
	}
}

type weightedCandidate struct {
	extra  float64
	weight float64
}
