// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

const (
	// QualityProviderName identifies the 5-level netquality predictor adapter.
	QualityProviderName = "netquality_5level"

	cachedPredictorMaxAge = 60 * time.Second
	medianDivisor         = 2.0
)

type nodeQualityMeta struct {
	nodeID            string
	ownerUserID       uint64
	ip                string
	asn               uint32
	hasGeo            bool
	geoLat            float64
	geoLon            float64
	geoSource         string
	geoManualOverride bool
}

type providerCache struct {
	predictor         *Predictor
	generation        uint64
	rollupGen         uint64
	matrixToken       string
	topologyToken     string
	netIntelGen       uint64
	syncedAt          time.Time
	nodes             []cpnode.OpenFlareNode
	nodesMeta         []nodeQualityMeta
	measuredRows      []*networkquality.OpenFlareNetworkQualityMatrix
	observedAdj       map[uint32][]uint32
	allEntries        []qualityapi.CompactQualityEntry
	medianExtraByNode map[string]float64
	exportFilterKey   string
	exportSnapshot    *qualityapi.CompactQualitySnapshot
}

// QualityProvider adapts the internal 5-level Predictor and matrix repository
// to the stable qualityapi.Provider interface consumed by SmartDNS.
type QualityProvider struct {
	mu       sync.Mutex
	snapshot atomic.Pointer[providerCache]
	live     bool
}

var (
	liveProvidersMu sync.Mutex
	liveProviders   []*QualityProvider
)

func registerLiveQualityProvider(p *QualityProvider) {
	if p == nil {
		return
	}
	liveProvidersMu.Lock()
	liveProviders = append(liveProviders, p)
	liveProvidersMu.Unlock()
}

func clearLiveQualityProviders() {
	liveProvidersMu.Lock()
	providers := append([]*QualityProvider(nil), liveProviders...)
	liveProvidersMu.Unlock()
	for _, p := range providers {
		if p != nil {
			p.snapshot.Store(nil)
		}
	}
}

// NewQualityProvider constructs a QualityProvider backed by live database state.
func NewQualityProvider() *QualityProvider {
	p := &QualityProvider{live: true}
	registerLiveQualityProvider(p)
	return p
}

// NewStaticQualityProvider constructs a QualityProvider pinned to an in-memory Predictor (for tests/backtests).
func NewStaticQualityProvider(predictor *Predictor) *QualityProvider {
	p := &QualityProvider{}
	if predictor != nil {
		p.snapshot.Store(&providerCache{
			predictor:  predictor,
			generation: predictor.generation,
			syncedAt:   time.Now().UTC(),
		})
	}
	return p
}

// Name returns the active quality provider identifier.
func (p *QualityProvider) Name() string {
	return QualityProviderName
}

// Generation returns the latest observed rollup generation.
func (p *QualityProvider) Generation() uint64 {
	if snap := p.snapshot.Load(); snap != nil && snap.generation > CurrentRollupGeneration() {
		return snap.generation
	}
	return CurrentRollupGeneration()
}

// EvaluateNode predicts unified link quality from nodeID to client without executing synchronous SQL on hot paths.
func (p *QualityProvider) EvaluateNode(ctx context.Context, nodeID string, client qualityapi.ClientProfile) qualityapi.NodeLinkQuality {
	trimmedID := strings.TrimSpace(nodeID)
	if trimmedID == "" {
		return qualityapi.DefaultFallbackQuality("")
	}
	if p.live && !settings.IsNetworkQualityEnabled(ctx) {
		p.snapshot.Store(nil)
		return qualityapi.DefaultFallbackQuality(trimmedID)
	}
	predictor := p.getPredictor(ctx)
	if predictor == nil {
		return qualityapi.DefaultFallbackQuality(trimmedID)
	}
	return mapPredictionToLinkQuality(trimmedID, predictor.Predict(toPredictQuery(trimmedID, client)))
}

// EvaluateNodes predicts unified link quality for a batch of candidate nodes.
func (p *QualityProvider) EvaluateNodes(ctx context.Context, nodeIDs []string, client qualityapi.ClientProfile) map[string]qualityapi.NodeLinkQuality {
	out := make(map[string]qualityapi.NodeLinkQuality, len(nodeIDs))
	if len(nodeIDs) == 0 {
		return out
	}
	if p.live && !settings.IsNetworkQualityEnabled(ctx) {
		p.snapshot.Store(nil)
		for _, id := range nodeIDs {
			out[id] = qualityapi.DefaultFallbackQuality(strings.TrimSpace(id))
		}
		return out
	}
	predictor := p.getPredictor(ctx)
	if predictor == nil {
		for _, id := range nodeIDs {
			trimmed := strings.TrimSpace(id)
			out[id] = qualityapi.DefaultFallbackQuality(trimmed)
		}
		return out
	}
	for _, id := range nodeIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			out[id] = qualityapi.DefaultFallbackQuality("")
			continue
		}
		res := predictor.Predict(toPredictQuery(trimmed, client))
		out[id] = mapPredictionToLinkQuality(trimmed, res)
	}
	return out
}

// ExportSnapshot exports measured matrix rows and per-node priors in CompactQualitySnapshot v1 format,
// reusing cached matrix rows, AS topology, and built CompactQualitySnapshot pointers when versions match.
func (p *QualityProvider) ExportSnapshot(ctx context.Context, nodeIDs []string) (*qualityapi.CompactQualitySnapshot, error) {
	if p.live && !settings.IsNetworkQualityEnabled(ctx) {
		p.snapshot.Store(nil)
		return qualityapi.FallbackProvider{}.ExportSnapshot(ctx, nodeIDs)
	}
	if !p.live {
		return p.exportStaticSnapshot(ctx, nodeIDs)
	}
	if !db.Available(ctx) {
		return qualityapi.FallbackProvider{}.ExportSnapshot(ctx, nodeIDs)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	tokens := networkquality.SyncVersionTokens(ctx)
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	next, err := p.refreshCacheLocked(ctx, p.snapshot.Load(), tokens, nodes, now)
	if err != nil {
		return nil, err
	}

	filterKey := canonicalNodeFilterKey(nodeIDs)
	if next.exportSnapshot != nil && next.exportFilterKey == filterKey {
		p.snapshot.Store(next)
		return next.exportSnapshot, nil
	}

	compiled := buildCompactSnapshotFromCache(next.nodes, next.allEntries, next.medianExtraByNode, nodeIDs, p.Generation())
	next.exportSnapshot = compiled
	next.exportFilterKey = filterKey
	p.snapshot.Store(next)
	return compiled, nil
}

func (p *QualityProvider) exportStaticSnapshot(ctx context.Context, nodeIDs []string) (*qualityapi.CompactQualitySnapshot, error) {
	snap := p.snapshot.Load()
	if snap == nil || snap.predictor == nil {
		return qualityapi.FallbackProvider{}.ExportSnapshot(ctx, nodeIDs)
	}
	nodes := make([]cpnode.OpenFlareNode, 0, len(snap.predictor.nodes))
	for _, n := range snap.predictor.nodes {
		nodes = append(nodes, n)
	}
	var measuredRows []*networkquality.OpenFlareNetworkQualityMatrix
	for _, rows := range snap.predictor.rowsByNode {
		measuredRows = append(measuredRows, rows...)
	}
	allEntries, medianExtraByNode := precomputeCompactMatrix(measuredRows)
	return buildCompactSnapshotFromCache(nodes, allEntries, medianExtraByNode, nodeIDs, p.Generation()), nil
}

func (p *QualityProvider) refreshCacheLocked(
	ctx context.Context,
	prev *providerCache,
	tokens networkquality.VersionTokens,
	nodes []cpnode.OpenFlareNode,
	now time.Time,
) (*providerCache, error) {
	curRollup := CurrentRollupGeneration()
	curNetIntel := netintel.Generation()
	enrichedNodes, nodesMeta := extractNodeQualityMeta(nodes)

	matrixChanged := prev == nil || prev.matrixToken != tokens.Matrix || prev.rollupGen != curRollup
	topologyChanged := prev == nil || prev.topologyToken != tokens.Topology
	nodesChanged := prev == nil || !equalNodeQualityMeta(prev.nodesMeta, nodesMeta)
	netIntelChanged := prev == nil || prev.netIntelGen != curNetIntel

	if !matrixChanged && !topologyChanged && !nodesChanged && !netIntelChanged && prev.predictor != nil {
		refreshed := *prev
		refreshed.syncedAt = now
		return &refreshed, nil
	}

	measuredRows, allEntries, medianExtraByNode, err := loadMeasuredCacheSlice(ctx, prev, matrixChanged)
	if err != nil {
		return nil, err
	}
	observedAdj := loadObservedTopologyAdj(ctx, prev, topologyChanged)

	var (
		exportSnap *qualityapi.CompactQualitySnapshot
		filterKey  string
	)
	if prev != nil && !matrixChanged && !nodesChanged {
		exportSnap = prev.exportSnapshot
		filterKey = prev.exportFilterKey
	}

	return &providerCache{
		predictor:         newLivePredictorWithAdj(enrichedNodes, measuredRows, observedAdj),
		generation:        curRollup,
		rollupGen:         curRollup,
		matrixToken:       tokens.Matrix,
		topologyToken:     tokens.Topology,
		netIntelGen:       curNetIntel,
		syncedAt:          now,
		nodes:             enrichedNodes,
		nodesMeta:         nodesMeta,
		measuredRows:      measuredRows,
		observedAdj:       observedAdj,
		allEntries:        allEntries,
		medianExtraByNode: medianExtraByNode,
		exportFilterKey:   filterKey,
		exportSnapshot:    exportSnap,
	}, nil
}

func loadMeasuredCacheSlice(
	ctx context.Context,
	prev *providerCache,
	matrixChanged bool,
) ([]*networkquality.OpenFlareNetworkQualityMatrix, []qualityapi.CompactQualityEntry, map[string]float64, error) {
	if !matrixChanged {
		return prev.measuredRows, prev.allEntries, prev.medianExtraByNode, nil
	}
	measuredRows, err := networkquality.ListOpenFlareNetworkQualityMatrixMeasured(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	allEntries, medianExtraByNode := precomputeCompactMatrix(measuredRows)
	return measuredRows, allEntries, medianExtraByNode, nil
}

func loadObservedTopologyAdj(ctx context.Context, prev *providerCache, topologyChanged bool) map[uint32][]uint32 {
	if !topologyChanged {
		return prev.observedAdj
	}
	edges, err := networkquality.ListOpenFlareASTopologyEdges(ctx, topologyEdgeQueryLimit)
	if err != nil {
		logger.WarnF(ctx, "[NetQuality] list AS topology edges warning: %v", err)
	}
	return buildObservedAdjacency(edges)
}

func precomputeCompactMatrix(
	measuredRows []*networkquality.OpenFlareNetworkQualityMatrix,
) ([]qualityapi.CompactQualityEntry, map[string]float64) {
	allEntries, extrasByNode := buildCompactQualityEntries(measuredRows)
	medianExtraByNode := make(map[string]float64, len(extrasByNode))
	for nodeID, extras := range extrasByNode {
		medianExtraByNode[nodeID] = round2(medianFloat64(extras))
	}
	return allEntries, medianExtraByNode
}

func buildCompactSnapshotFromCache(
	nodes []cpnode.OpenFlareNode,
	allEntries []qualityapi.CompactQualityEntry,
	medianExtraByNode map[string]float64,
	nodeIDs []string,
	gen uint64,
) *qualityapi.CompactQualitySnapshot {
	allowed := makeNodeFilterSet(nodeIDs)
	entries := allEntries
	if len(allowed) > 0 {
		entries = make([]qualityapi.CompactQualityEntry, 0, len(allEntries))
		for _, entry := range allEntries {
			if allowed[entry.NodeID] {
				entries = append(entries, entry)
			}
		}
	}
	nodeDefaults := make(map[string]qualityapi.CompactNodePrior, len(nodes))
	for _, n := range nodes {
		if len(allowed) > 0 && !allowed[n.NodeID] {
			continue
		}
		nodeDefaults[n.NodeID] = qualityapi.CompactNodePrior{
			ASN:         n.ASN,
			Latitude:    n.GeoLatitude,
			Longitude:   n.GeoLongitude,
			MedianExtra: medianExtraByNode[n.NodeID],
		}
	}
	return &qualityapi.CompactQualitySnapshot{
		SchemaVersion: qualityapi.CompactSnapshotSchemaVersion,
		Generation:    gen,
		GeneratedAt:   time.Now().UTC(),
		ProviderName:  QualityProviderName,
		Entries:       entries,
		NodeDefaults:  nodeDefaults,
	}
}

func extractNodeQualityMeta(nodes []cpnode.OpenFlareNode) ([]cpnode.OpenFlareNode, []nodeQualityMeta) {
	enriched := make([]cpnode.OpenFlareNode, len(nodes))
	metas := make([]nodeQualityMeta, 0, len(nodes))
	for i := range nodes {
		n := nodes[i]
		n.NodeID = strings.TrimSpace(n.NodeID)
		n.IP = strings.TrimSpace(n.IP)
		n.GeoSource = strings.TrimSpace(n.GeoSource)
		if n.ASN == 0 && n.IP != "" {
			netintel.EnrichNodeASN(&n)
		}
		enriched[i] = n

		meta := nodeQualityMeta{
			nodeID:            n.NodeID,
			ownerUserID:       n.OwnerUserID,
			ip:                n.IP,
			asn:               n.ASN,
			geoSource:         n.GeoSource,
			geoManualOverride: n.GeoManualOverride,
		}
		if n.GeoLatitude != nil && n.GeoLongitude != nil && isValidCoord(*n.GeoLatitude, *n.GeoLongitude) {
			meta.hasGeo = true
			meta.geoLat = *n.GeoLatitude
			meta.geoLon = *n.GeoLongitude
		}
		metas = append(metas, meta)
	}
	slices.SortFunc(metas, func(a, b nodeQualityMeta) int {
		return strings.Compare(a.nodeID, b.nodeID)
	})
	return enriched, metas
}

func equalNodeQualityMeta(a, b []nodeQualityMeta) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func canonicalNodeFilterKey(nodeIDs []string) string {
	allowed := makeNodeFilterSet(nodeIDs)
	if len(allowed) == 0 {
		return ""
	}
	keys := make([]string, 0, len(allowed))
	for id := range allowed {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	return strings.Join(keys, "\x00")
}

func buildCompactQualityEntries(
	measuredRows []*networkquality.OpenFlareNetworkQualityMatrix,
) ([]qualityapi.CompactQualityEntry, map[string][]float64) {
	entries := make([]qualityapi.CompactQualityEntry, 0, len(measuredRows))
	extrasByNode := make(map[string][]float64)
	for _, row := range measuredRows {
		if row == nil || row.NodeID == "" || row.ClientASN == 0 || row.DataSource != networkquality.QualityMatrixDataSourceMeasured {
			continue
		}
		if row.EffectiveRTTMs <= 0 {
			continue
		}
		p95 := row.EffectiveRTTMs
		if row.MeasurementSource == networkquality.SourceTCPPassive {
			switch {
			case row.ShortRTTP95Ms > p95 && row.ShortSampleCount >= p95MinSamples:
				p95 = row.ShortRTTP95Ms
			case row.TCPRTTP95Ms > p95:
				p95 = row.TCPRTTP95Ms
			}
		}
		var p95Weight float64
		if row.MeasurementSource == networkquality.SourceTCPPassive {
			p95Samples := row.TCPSampleCount
			if row.ShortSampleCount >= p95MinSamples {
				p95Samples = row.ShortSampleCount
			}
			p95Weight = computeDynamicP95Weight(p95Samples, row.DistinctPrefixCount)
		}
		obsRTT := row.ObservedRTTMs
		if obsRTT <= 0 {
			obsRTT = row.EffectiveRTTMs
		}
		predRTT := row.PredictedRTTMs
		if predRTT <= 0 {
			predRTT = row.EffectiveRTTMs
		}
		state := strings.TrimSpace(row.QualityState)
		if state == "" {
			state = qualityapi.QualityStateHealthy
		}
		geoKnown := hasKnownRowGeoBase(row)
		if geoKnown {
			extrasByNode[row.NodeID] = append(extrasByNode[row.NodeID], row.EffectiveRTTMs-row.GeoBaseRTTMs)
		}
		entries = append(entries, qualityapi.CompactQualityEntry{
			NodeID:          row.NodeID,
			ClientASN:       row.ClientASN,
			ClientCountry:   strings.ToUpper(strings.TrimSpace(row.ClientCountry)),
			ClientRegion:    strings.ToUpper(strings.TrimSpace(row.ClientRegion)),
			IPFamily:        normalizePredictorIPFamily(row.IPFamily),
			Level:           normalizePredictorAggLevel(row.AggregationLevel),
			EffectiveRTTMs:  round2(row.EffectiveRTTMs),
			ObservedRTTMs:   round2(obsRTT),
			PredictedRTTMs:  round2(predRTT),
			RTTP95Ms:        round2(p95),
			P95Weight:       p95Weight,
			LossRate:        round4(selectDirectLossRate(row, row.MeasurementSource)),
			Confidence:      round4(clampConfidence(row.Confidence)),
			QualityState:    state,
			ExplorePriority: round4(clampUnit(row.ExplorePriority, exploreMinPriority, exploreMaxPriority)),
			GeoBaseRTTMs:    round2(max(0.0, row.GeoBaseRTTMs)),
			GeoBaseKnown:    geoKnown,
			SourceTier:      tierFromAggregationLevel(row.AggregationLevel),
		})
	}
	return entries, extrasByNode
}

func (p *QualityProvider) isCacheFreshForPredict(snap *providerCache, now time.Time) bool {
	if snap == nil || snap.predictor == nil {
		return false
	}
	if !p.live {
		return true
	}
	curTokens := networkquality.CurrentVersionTokens()
	return snap.matrixToken == curTokens.Matrix &&
		snap.topologyToken == curTokens.Topology &&
		snap.rollupGen == CurrentRollupGeneration() &&
		snap.netIntelGen == netintel.Generation() &&
		now.Sub(snap.syncedAt) <= cachedPredictorMaxAge
}

func (p *QualityProvider) getPredictor(ctx context.Context) *Predictor {
	if p.live && !settings.IsNetworkQualityEnabled(ctx) {
		p.snapshot.Store(nil)
		return nil
	}
	now := time.Now().UTC()
	if snap := p.snapshot.Load(); p.isCacheFreshForPredict(snap, now) {
		return snap.predictor
	}
	if !p.live || !db.Available(ctx) {
		if snap := p.snapshot.Load(); snap != nil {
			return snap.predictor
		}
		return nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	now = time.Now().UTC()
	prev := p.snapshot.Load()
	if p.isCacheFreshForPredict(prev, now) {
		return prev.predictor
	}

	tokens := networkquality.SyncVersionTokens(ctx)
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		if prev != nil {
			return prev.predictor
		}
		return nil
	}
	next, err := p.refreshCacheLocked(ctx, prev, tokens, nodes, now)
	if err != nil || next == nil || next.predictor == nil {
		if prev != nil {
			return prev.predictor
		}
		return nil
	}
	p.snapshot.Store(next)
	return next.predictor
}

func toPredictQuery(nodeID string, client qualityapi.ClientProfile) PredictQuery {
	ipFamily := strings.ToLower(strings.TrimSpace(client.IPFamily))
	if ipFamily == "" && strings.TrimSpace(client.ClientIP) != "" {
		ipFamily = pkgnetintel.DetectIPFamily(client.ClientIP)
	}
	return PredictQuery{
		NodeID:        nodeID,
		ClientASN:     client.ASN,
		ClientCountry: client.CountryISO,
		ClientRegion:  client.RegionCode,
		IPFamily:      ipFamily,
		ClientLat:     client.Latitude,
		ClientLon:     client.Longitude,
		GeoAccuracyKm: client.GeoAccuracyKm,
		GeoSource:     client.GeoSource,
		AnycastStatus: client.AnycastStatus,
	}
}

func mapPredictionToLinkQuality(nodeID string, res PredictionResult) qualityapi.NodeLinkQuality {
	tier := qualityapi.SourceTierGeoPrior
	switch res.PredictionMethod {
	case PredictionMethodExactRegion:
		tier = qualityapi.SourceTierMeasuredRegion
	case PredictionMethodCountryRollup:
		tier = qualityapi.SourceTierMeasuredCountry
	case PredictionMethodInferredUpstream, PredictionMethodSimilarNode:
		tier = qualityapi.SourceTierInferred
	}
	return qualityapi.NodeLinkQuality{
		NodeID:          nodeID,
		EffectiveRTTMs:  res.RTTMs,
		ObservedRTTMs:   res.ObservedRTTMs,
		PredictedRTTMs:  res.PredictedRTTMs,
		RTTP95Ms:        res.RTTP95Ms,
		P95Weight:       res.P95Weight,
		DispersionMs:    res.CandidateDispersionMs,
		LossRate:        res.LossRate,
		Confidence:      res.Confidence,
		QualityScore:    ComputeQualityScore(res),
		QualityState:    res.QualityState,
		ExplorePriority: res.ExplorePriority,
		GeoBaseRTTMs:    res.GeoBaseRTTMs,
		GeoBaseKnown:    res.GeoBaseKnown,
		SourceTier:      tier,
		ProviderDetail:  res.PredictionMethod,
		AnycastIsolated: res.AnycastIsolated,
		LastObservedAt:  res.LastObservedAt,
	}
}

func tierFromAggregationLevel(level string) string {
	if strings.EqualFold(strings.TrimSpace(level), networkquality.QualityAggregationLevelRegion) {
		return qualityapi.SourceTierMeasuredRegion
	}
	return qualityapi.SourceTierMeasuredCountry
}

func clampConfidence(conf float64) float64 {
	if conf <= 0 || math.IsNaN(conf) || math.IsInf(conf, 0) {
		return directDefaultConfidence
	}
	return math.Max(minSampleConfidence, math.Min(maxSampleConfidence, conf))
}

func makeNodeFilterSet(nodeIDs []string) map[string]bool {
	if len(nodeIDs) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			allowed[trimmed] = true
		}
	}
	return allowed
}

func medianFloat64(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / medianDivisor
}
