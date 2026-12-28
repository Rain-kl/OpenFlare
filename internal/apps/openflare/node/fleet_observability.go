// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	fleetRange1h  = "1h"
	fleetRange6h  = "6h"
	fleetRange24h = "24h"
	fleetRange7d  = "7d"
	fleetRange30d = "30d"

	fleetResourceWarningPct   = 75.0
	fleetResourceCriticalPct  = 90.0
	fleetSuccessRateSLOPct    = 99.5
	fleetSuccessRateCritPct   = 99.0
	fleetLatencyWarnMs        = 250.0
	fleetMinRequestsForRate   = 20
	fleetLiveRPSWindow        = 5 * time.Minute
	fleetHealthLookback       = time.Hour
	fleetLatestMetricLookback = 10 * time.Minute
	fleetRPSSparklinePoints   = 12
	fleetCacheTTL             = 5 * time.Second
	fleetCacheMaxEntries      = 64
	observabilityStreamTick   = 10 * time.Second
	observabilityHeartbeat    = 15 * time.Second
	observabilityLifetime     = 5 * time.Minute
	observabilityReadTimeout  = 15 * time.Second
	usPerMs                   = 1000.0
	percentFactor             = 100.0

	fleetHealthHealthy     = "healthy"
	fleetHealthWarning     = "warning"
	fleetHealthCritical    = "critical"
	fleetHealthOffline     = "offline"
	fleetHealthQuarantined = "quarantined"
	fleetHealthPending     = "pending"

	fleetRankOffline     = 5
	fleetRankCritical    = 4
	fleetRankWarning     = 3
	fleetRankQuarantined = 2
	fleetRankPending     = 1

	fleetSegmentOnline      = "online"
	fleetSegmentWarning     = "warning"
	fleetSegmentOffline     = "offline"
	fleetSegmentQuarantined = "quarantined"
	fleetSegmentUntracked   = "untracked"
)

var (
	fleetStreamInterval = observabilityStreamTick
	fleetStreamCache    struct {
		mu      sync.Mutex
		entries map[string]cachedFleetObservability
	}
)

type cachedFleetObservability struct {
	view      *FleetObservabilityView
	expiresAt time.Time
}

func getCachedFleetObservability(key string) (*FleetObservabilityView, bool) {
	fleetStreamCache.mu.Lock()
	defer fleetStreamCache.mu.Unlock()
	if fleetStreamCache.entries == nil {
		return nil, false
	}
	entry, ok := fleetStreamCache.entries[key]
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return entry.view, true
}

func setCachedFleetObservability(key string, view *FleetObservabilityView) {
	fleetStreamCache.mu.Lock()
	defer fleetStreamCache.mu.Unlock()
	if fleetStreamCache.entries == nil {
		fleetStreamCache.entries = make(map[string]cachedFleetObservability)
	}
	now := time.Now()
	if len(fleetStreamCache.entries) > fleetCacheMaxEntries {
		for k, v := range fleetStreamCache.entries {
			if now.After(v.expiresAt) {
				delete(fleetStreamCache.entries, k)
			}
		}
	}
	fleetStreamCache.entries[key] = cachedFleetObservability{
		view:      view,
		expiresAt: now.Add(fleetCacheTTL),
	}
}

func streamObservabilityUpdates(
	ctx context.Context,
	eventName string,
	initial any,
	send func(string, any) bool,
	load func(context.Context) (any, error),
) {
	streamCtx, cancel := context.WithTimeout(ctx, observabilityLifetime)
	defer cancel()
	refresh := time.NewTicker(fleetStreamInterval)
	defer refresh.Stop()
	heartbeat := time.NewTicker(observabilityHeartbeat)
	defer heartbeat.Stop()

	if !send("heartbeat", "") || !send(eventName, initial) {
		return
	}
	for {
		select {
		case <-streamCtx.Done():
			return
		case <-heartbeat.C:
			if !send("heartbeat", "") {
				return
			}
		case <-refresh.C:
			readCtx, readCancel := context.WithTimeout(streamCtx, observabilityReadTimeout)
			next, err := load(readCtx)
			readCancel()
			if err != nil {
				if streamCtx.Err() != nil {
					return
				}
				logger.ErrorF(streamCtx, "[NodeObservability] stream %s failed: %v", eventName, err)
				if !send("stream-error", eventName) {
					return
				}
				continue
			}
			if !send(eventName, next) {
				return
			}
		}
	}
}

type fleetRangeSpec struct {
	key           string
	bucketCount   int
	bucketSeconds int64
}

func parseFleetRangeSpec(raw string) (fleetRangeSpec, error) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if key == "" {
		key = fleetRange24h
	}
	switch key {
	case fleetRange1h:
		return fleetRangeSpec{key: fleetRange1h, bucketCount: 24, bucketSeconds: 150}, nil
	case fleetRange6h:
		return fleetRangeSpec{key: fleetRange6h, bucketCount: 24, bucketSeconds: 900}, nil
	case fleetRange24h:
		return fleetRangeSpec{key: fleetRange24h, bucketCount: 24, bucketSeconds: 3600}, nil
	case fleetRange7d:
		return fleetRangeSpec{key: fleetRange7d, bucketCount: 28, bucketSeconds: 21600}, nil
	case fleetRange30d:
		return fleetRangeSpec{key: fleetRange30d, bucketCount: 30, bucketSeconds: 86400}, nil
	default:
		return fleetRangeSpec{}, newValidationError(errInvalidNodeObservabilityQuery)
	}
}

// FleetObservabilityQuery filters the fleet observability summary endpoint.
type FleetObservabilityQuery struct {
	Range string `form:"range"`
	Geo   string `form:"geo"`
}

// FleetThresholds exposes the backend-authoritative alert thresholds used for classification and chart guides.
type FleetThresholds struct {
	CPUWarningPct      float64 `json:"cpu_warning_pct"`
	CPUCriticalPct     float64 `json:"cpu_critical_pct"`
	MemoryWarningPct   float64 `json:"memory_warning_pct"`
	MemoryCriticalPct  float64 `json:"memory_critical_pct"`
	StorageWarningPct  float64 `json:"storage_warning_pct"`
	StorageCriticalPct float64 `json:"storage_critical_pct"`
	SuccessRateSLOPct  float64 `json:"success_rate_slo_pct"`
	SuccessRateCritPct float64 `json:"success_rate_critical_pct"`
	LatencyWarningMs   float64 `json:"latency_warning_ms"`
}

// FleetObservabilitySummary aggregates fleet-wide health KPIs for the selected range and geo scope.
type FleetObservabilitySummary struct {
	TotalNodes           int      `json:"total_nodes"`
	OnlineNodes          int      `json:"online_nodes"`
	OfflineNodes         int      `json:"offline_nodes"`
	PendingNodes         int      `json:"pending_nodes"`
	QuarantinedNodes     int      `json:"quarantined_nodes"`
	AnomalyNodes         int      `json:"anomaly_nodes"`
	CriticalNodes        int      `json:"critical_nodes"`
	WarningNodes         int      `json:"warning_nodes"`
	ResourceAnomalyNodes int      `json:"resource_anomaly_nodes"`
	HighCPUNodes         int      `json:"high_cpu_nodes"`
	HighMemoryNodes      int      `json:"high_memory_nodes"`
	HighStorageNodes     int      `json:"high_storage_nodes"`
	UptimePercent        *float64 `json:"uptime_percent"`
	SuccessRatePercent   *float64 `json:"success_rate_percent"`
	TotalRequests        int64    `json:"total_requests"`
	Status4xxCount       int64    `json:"status_4xx_count"`
	Status5xxCount       int64    `json:"status_5xx_count"`
	CurrentRPS           float64  `json:"current_rps"`
	PeakRPS              float64  `json:"peak_rps"`
	AvgRequestTimeMs     *float64 `json:"avg_request_time_ms"`
	P95RequestTimeMs     *float64 `json:"p95_request_time_ms"`
	AvgTCPRTTMs          *float64 `json:"avg_tcp_rtt_ms"`
	P95TCPRTTMs          *float64 `json:"p95_tcp_rtt_ms"`
	AvgOriginTCPRTTMs    *float64 `json:"avg_origin_tcp_rtt_ms"`
	P95OriginTCPRTTMs    *float64 `json:"p95_origin_tcp_rtt_ms"`
	AvgCPUPercent        *float64 `json:"avg_cpu_percent"`
	AvgMemoryPercent     *float64 `json:"avg_memory_percent"`
	AvgStoragePercent    *float64 `json:"avg_storage_percent"`
	PeakCPUNode          string   `json:"peak_cpu_node,omitempty"`
	PeakCPUPercent       *float64 `json:"peak_cpu_percent,omitempty"`
	PeakMemoryNode       string   `json:"peak_memory_node,omitempty"`
	PeakMemoryPercent    *float64 `json:"peak_memory_percent,omitempty"`
	PeakStorageNode      string   `json:"peak_storage_node,omitempty"`
	PeakStoragePercent   *float64 `json:"peak_storage_percent,omitempty"`
}

// FleetTrendPoint is one time bucket of fleet-wide traffic, success rate, latency, and resource waterlines.
type FleetTrendPoint struct {
	BucketStartedAt    time.Time `json:"bucket_started_at"`
	RequestCount       int64     `json:"request_count"`
	RPS                float64   `json:"rps"`
	Status4xxCount     int64     `json:"status_4xx_count"`
	Status5xxCount     int64     `json:"status_5xx_count"`
	SuccessRatePercent *float64  `json:"success_rate_percent"`
	Error5xxPercent    *float64  `json:"error_5xx_percent"`
	Error4xxPercent    *float64  `json:"error_4xx_percent"`
	AvgRequestTimeMs   *float64  `json:"avg_request_time_ms"`
	P95RequestTimeMs   *float64  `json:"p95_request_time_ms"`
	AvgTCPRTTMs        *float64  `json:"avg_tcp_rtt_ms"`
	P95TCPRTTMs        *float64  `json:"p95_tcp_rtt_ms"`
	AvgOriginTCPRTTMs  *float64  `json:"avg_origin_tcp_rtt_ms"`
	P95OriginTCPRTTMs  *float64  `json:"p95_origin_tcp_rtt_ms"`
	AvgCPUPercent      *float64  `json:"avg_cpu_percent"`
	AvgMemoryPercent   *float64  `json:"avg_memory_percent"`
	AvgStoragePercent  *float64  `json:"avg_storage_percent"`
	OnlineNodes        int       `json:"online_nodes"`
	TrackedNodes       int       `json:"tracked_nodes"`
	HasWarning         bool      `json:"has_warning"`
	HasOffline         bool      `json:"has_offline"`
}

// FleetNodeTraffic holds request counts for the matching uptime segment and trend point.
type FleetNodeTraffic struct {
	RequestCount   int64 `json:"request_count"`
	Status5xxCount int64 `json:"status_5xx_count"`
}

// FleetNodeRow summarizes one edge node's availability, request health, throughput, latency, and resource pressure.
type FleetNodeRow struct {
	ID                  uint                `json:"id"`
	NodeID              string              `json:"node_id"`
	Name                string              `json:"name"`
	IP                  string              `json:"ip"`
	GeoName             string              `json:"geo_name"`
	CurrentVersion      string              `json:"current_version"`
	Status              string              `json:"status"`
	EdgeStatus          string              `json:"edge_status"`
	HealthState         string              `json:"health_state"`
	LastSeenAt          any                 `json:"last_seen_at"`
	ActiveAlertCount    int                 `json:"active_alert_count"`
	CriticalAlertCount  int                 `json:"critical_alert_count"`
	WarningAlertCount   int                 `json:"warning_alert_count"`
	UptimePercent       *float64            `json:"uptime_percent"`
	UptimeSegments      []string            `json:"uptime_segments"`
	UptimeTraffic       []FleetNodeTraffic  `json:"uptime_traffic"`
	RequestCount        int64               `json:"request_count"`
	Status4xxCount      int64               `json:"status_4xx_count"`
	Status5xxCount      int64               `json:"status_5xx_count"`
	SuccessRatePercent  *float64            `json:"success_rate_percent"`
	CurrentRPS          float64             `json:"current_rps"`
	RPSSparkline        []float64           `json:"rps_sparkline"`
	AvgRequestTimeMs    *float64            `json:"avg_request_time_ms"`
	P95RequestTimeMs    *float64            `json:"p95_request_time_ms"`
	AvgTCPRTTMs         *float64            `json:"avg_tcp_rtt_ms"`
	P95TCPRTTMs         *float64            `json:"p95_tcp_rtt_ms"`
	AvgOriginTCPRTTMs   *float64            `json:"avg_origin_tcp_rtt_ms"`
	P95OriginTCPRTTMs   *float64            `json:"p95_origin_tcp_rtt_ms"`
	CPUUsagePercent     *float64            `json:"cpu_usage_percent"`
	MemoryUsagePercent  *float64            `json:"memory_usage_percent"`
	StorageUsagePercent *float64            `json:"storage_usage_percent"`
	NetIn               *int64              `json:"net_in"`
	NetOut              *int64              `json:"net_out"`
	TCPConnections      *int                `json:"tcp_connections"`
	UDPConnections      *int                `json:"udp_connections"`
	EdgeConnections     int64               `json:"edge_connections"`
	IssueTags           []string            `json:"issue_tags"`
	Tags                []cpnode.TagSummary `json:"tags"`
}

// FleetObservabilityView is the fleet-level edge node observability API response.
type FleetObservabilityView struct {
	GeneratedAt   time.Time                 `json:"generated_at"`
	Range         string                    `json:"range"`
	BucketSeconds int64                     `json:"bucket_seconds"`
	AvailableGeos []string                  `json:"available_geos"`
	Thresholds    FleetThresholds           `json:"thresholds"`
	Summary       FleetObservabilitySummary `json:"summary"`
	Trends        []FleetTrendPoint         `json:"trends"`
	Nodes         []FleetNodeRow            `json:"nodes"`
}

type fleetResourceAcc struct {
	cpuSum   float64
	cpuCount int64
	memSum   float64
	memCount int64
	dskSum   float64
	dskCount int64
}

type fleetAccessAcc struct {
	req            int64
	s4xx           int64
	s5xx           int64
	latSum         float64
	latCount       int64
	rttSum         float64
	rttCount       int64
	originRTTSum   float64
	originRTTCount int64
}

type fleetInputs struct {
	spec               fleetRangeSpec
	now                time.Time
	startBucketEpoch   int64
	geoFilter          string
	latestSnapshots    map[string]*model.OpenFlareMetricSnapshot
	eventsByNode       map[string][]*model.OpenFlareHealthEvent
	tagsByNode         map[string][]cpnode.TagSummary
	liveReqByNode      map[string]int64
	metricByNode       map[string]map[int64]analyticsmodel.NodeMetricPerformanceBucket
	resByBucket        map[int64]*fleetResourceAcc
	accessByBucket     map[int64]*fleetAccessAcc
	accessByNode       map[string]*fleetAccessAcc
	recentHealthByNode map[string]*fleetAccessAcc
	trafficByNode      map[string][]FleetNodeTraffic
	quantiles          analyticsmodel.NodeAccessLogLatencyQuantiles
}

type fleetOnlineAccum struct {
	onlineBuckets  int
	trackedBuckets int
	latSum         float64
	latCount       int64
	rttSum         float64
	rttCount       int64
	originRTTSum   float64
	originRTTCount int64
	cpuSum         float64
	cpuCount       int
	memSum         float64
	memCount       int
	diskSum        float64
	diskCount      int
}

func defaultFleetThresholds() FleetThresholds {
	return FleetThresholds{
		CPUWarningPct:      fleetResourceWarningPct,
		CPUCriticalPct:     fleetResourceCriticalPct,
		MemoryWarningPct:   fleetResourceWarningPct,
		MemoryCriticalPct:  fleetResourceCriticalPct,
		StorageWarningPct:  fleetResourceWarningPct,
		StorageCriticalPct: fleetResourceCriticalPct,
		SuccessRateSLOPct:  fleetSuccessRateSLOPct,
		SuccessRateCritPct: fleetSuccessRateCritPct,
		LatencyWarningMs:   fleetLatencyWarnMs,
	}
}

// GetFleetObservability aggregates fleet-wide edge node health, uptime, request success, RPS, latency, and resource waterlines.
func GetFleetObservability(ctx context.Context, query FleetObservabilityQuery) (*FleetObservabilityView, error) {
	spec, err := parseFleetRangeSpec(query.Range)
	if err != nil {
		return nil, err
	}
	geoFilter := strings.TrimSpace(query.Geo)
	cacheKey := spec.key + "\x00" + geoFilter
	if cached, ok := getCachedFleetObservability(cacheKey); ok {
		return cached, nil
	}
	now := time.Now().UTC()
	endBucketEpoch := (now.Unix() / spec.bucketSeconds) * spec.bucketSeconds
	startBucketEpoch := endBucketEpoch - int64(spec.bucketCount-1)*spec.bucketSeconds

	allNodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	edgeNodes, availableGeos, scopedNodes := filterEdgeNodesForFleet(allNodes, geoFilter)

	view := &FleetObservabilityView{
		GeneratedAt:   now,
		Range:         spec.key,
		BucketSeconds: spec.bucketSeconds,
		AvailableGeos: availableGeos,
		Thresholds:    defaultFleetThresholds(),
		Trends:        make([]FleetTrendPoint, spec.bucketCount),
		Nodes:         make([]FleetNodeRow, 0, len(scopedNodes)),
	}
	for i := range view.Trends {
		view.Trends[i].BucketStartedAt = time.Unix(startBucketEpoch+int64(i)*spec.bucketSeconds, 0).UTC()
	}
	if len(edgeNodes) == 0 || len(scopedNodes) == 0 {
		return view, nil
	}

	inputs, err := loadFleetInputs(ctx, spec, now, startBucketEpoch, geoFilter, scopedNodes)
	if err != nil {
		return nil, err
	}
	populateFleetNodesAndSummary(view, scopedNodes, inputs)
	populateFleetTrends(view, inputs)
	sortFleetNodeRows(view.Nodes)
	setCachedFleetObservability(cacheKey, view)
	return view, nil
}

func loadFleetInputs(
	ctx context.Context,
	spec fleetRangeSpec,
	now time.Time,
	startBucketEpoch int64,
	geoFilter string,
	scopedNodes []cpnode.OpenFlareNode,
) (*fleetInputs, error) {
	since := time.Unix(startBucketEpoch, 0).UTC()
	nodeIDs := make([]string, len(scopedNodes))
	nodeIDSet := make(map[string]struct{}, len(scopedNodes))
	for i, n := range scopedNodes {
		nodeIDs[i] = n.NodeID
		nodeIDSet[n.NodeID] = struct{}{}
	}
	latestSince := now.Add(-fleetLatestMetricLookback)
	if since.Before(latestSince) {
		latestSince = since
	}
	latestSnapshotRows, err := cpobs.ListLatestMetricSnapshotsSince(ctx, "", latestSince)
	if err != nil {
		return nil, err
	}
	activeEvents, err := cpobs.ListActiveHealthEventsByNodeIDs(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	tagsByNode, err := cpnode.ListTagSummariesByNodeIDs(ctx, nodeIDs)
	if err != nil && ctx.Err() == nil {
		logger.ErrorF(ctx, "[NodeObservability] load node tags failed: %v", err)
	}
	metricBuckets, err := cpobs.NodeMetricBuckets(ctx, nodeIDs, since, now, spec.bucketSeconds)
	if err != nil {
		return nil, err
	}
	logQuery := model.OpenFlareAccessLogQuery{Since: since, Until: now}
	accessBuckets, err := cpobs.NodePerformanceBuckets(ctx, logQuery, spec.bucketSeconds)
	if err != nil {
		return nil, err
	}
	quantiles, err := cpobs.LatencyQuantiles(ctx, logQuery, spec.bucketSeconds)
	if err != nil && ctx.Err() == nil {
		logger.ErrorF(ctx, "[NodeObservability] load latency quantiles failed: %v", err)
	}
	liveAggs, err := cpobs.NodeAggregatesAccessLogs(ctx, model.OpenFlareAccessLogQuery{
		Since: now.Add(-fleetLiveRPSWindow),
		Until: now,
	})
	if err != nil && ctx.Err() == nil {
		logger.ErrorF(ctx, "[NodeObservability] load live RPS aggregates failed: %v", err)
	}
	healthBuckets, err := cpobs.NodePerformanceBuckets(ctx, model.OpenFlareAccessLogQuery{
		Since: now.Add(-fleetHealthLookback),
		Until: now,
	}, int64(fleetHealthLookback.Seconds()))
	if err != nil {
		return nil, err
	}

	liveReqByNode := make(map[string]int64, len(liveAggs))
	for _, agg := range liveAggs {
		liveReqByNode[agg.NodeID] = agg.RequestCount
	}
	metricByNode, resByBucket := indexFleetMetricBuckets(metricBuckets, nodeIDSet, spec.bucketCount)
	accessByBucket, accessByNode, trafficByNode := indexFleetAccessBuckets(accessBuckets, nodeIDSet, startBucketEpoch, spec)
	recentHealthByNode := indexRecentHealthByNode(healthBuckets, nodeIDSet)

	return &fleetInputs{
		spec:               spec,
		now:                now,
		startBucketEpoch:   startBucketEpoch,
		geoFilter:          geoFilter,
		latestSnapshots:    observability.LatestMetricSnapshotsByNode(latestSnapshotRows),
		eventsByNode:       observability.ActiveHealthEventsByNode(activeEvents),
		tagsByNode:         tagsByNode,
		liveReqByNode:      liveReqByNode,
		metricByNode:       metricByNode,
		resByBucket:        resByBucket,
		accessByBucket:     accessByBucket,
		accessByNode:       accessByNode,
		recentHealthByNode: recentHealthByNode,
		trafficByNode:      trafficByNode,
		quantiles:          quantiles,
	}, nil
}

func indexFleetMetricBuckets(
	rows []analyticsmodel.NodeMetricPerformanceBucket,
	nodeIDSet map[string]struct{},
	bucketCount int,
) (map[string]map[int64]analyticsmodel.NodeMetricPerformanceBucket, map[int64]*fleetResourceAcc) {
	byNode := make(map[string]map[int64]analyticsmodel.NodeMetricPerformanceBucket)
	byBucket := make(map[int64]*fleetResourceAcc, bucketCount)
	for _, row := range rows {
		if _, ok := nodeIDSet[row.NodeID]; !ok {
			continue
		}
		if byNode[row.NodeID] == nil {
			byNode[row.NodeID] = make(map[int64]analyticsmodel.NodeMetricPerformanceBucket)
		}
		byNode[row.NodeID][row.BucketEpoch] = row
		acc := byBucket[row.BucketEpoch]
		if acc == nil {
			acc = &fleetResourceAcc{}
			byBucket[row.BucketEpoch] = acc
		}
		acc.cpuSum += row.CPUSum
		acc.cpuCount += row.CPUCount
		acc.memSum += row.MemoryRatioSum
		acc.memCount += row.MemoryRatioCount
		acc.dskSum += row.StorageRatioSum
		acc.dskCount += row.StorageRatioCount
	}
	return byNode, byBucket
}

func indexFleetAccessBuckets(
	rows []analyticsmodel.NodeAccessLogPerformanceBucket,
	nodeIDSet map[string]struct{},
	startEpoch int64,
	spec fleetRangeSpec,
) (map[int64]*fleetAccessAcc, map[string]*fleetAccessAcc, map[string][]FleetNodeTraffic) {
	byBucket := make(map[int64]*fleetAccessAcc, spec.bucketCount)
	byNode := make(map[string]*fleetAccessAcc)
	trafficByNode := make(map[string][]FleetNodeTraffic, len(nodeIDSet))
	for id := range nodeIDSet {
		trafficByNode[id] = make([]FleetNodeTraffic, spec.bucketCount)
	}
	for _, row := range rows {
		traffic := trafficByNode[row.NodeID]
		offset := row.BucketEpoch - startEpoch
		if traffic == nil || offset < 0 || offset >= int64(spec.bucketCount)*spec.bucketSeconds {
			continue
		}
		addAccessRow(&byBucket, row.BucketEpoch, row)
		addAccessRow(&byNode, row.NodeID, row)
		point := &traffic[offset/spec.bucketSeconds]
		point.RequestCount += row.RequestCount
		point.Status5xxCount += row.Status5xxCount
	}
	return byBucket, byNode, trafficByNode
}

func indexRecentHealthByNode(rows []analyticsmodel.NodeAccessLogPerformanceBucket, nodeIDSet map[string]struct{}) map[string]*fleetAccessAcc {
	byNode := make(map[string]*fleetAccessAcc, len(nodeIDSet))
	for _, row := range rows {
		if _, ok := nodeIDSet[row.NodeID]; !ok {
			continue
		}
		addAccessRow(&byNode, row.NodeID, row)
	}
	return byNode
}

func addAccessRow[K comparable](dst *map[K]*fleetAccessAcc, key K, row analyticsmodel.NodeAccessLogPerformanceBucket) {
	acc := (*dst)[key]
	if acc == nil {
		acc = &fleetAccessAcc{}
		(*dst)[key] = acc
	}
	acc.req += row.RequestCount
	acc.s4xx += row.Status4xxCount
	acc.s5xx += row.Status5xxCount
	acc.latSum += row.LatencySumMs
	acc.latCount += row.LatencyCount
	acc.rttSum += row.TCPRTTUsSum
	acc.rttCount += row.TCPRTTCount
	acc.originRTTSum += row.OriginTCPRTTUsSum
	acc.originRTTCount += row.OriginTCPRTTCount
}

func populateFleetNodesAndSummary(view *FleetObservabilityView, scopedNodes []cpnode.OpenFlareNode, in *fleetInputs) {
	summary := &view.Summary
	summary.TotalNodes = len(scopedNodes)
	var acc fleetOnlineAccum

	for _, n := range scopedNodes {
		row := buildFleetNodeRow(n, view.Trends, in, summary, &acc)
		view.Nodes = append(view.Nodes, row)
	}
	finalizeFleetSummary(summary, in, &acc)
}

func buildFleetNodeRow(
	n cpnode.OpenFlareNode,
	trends []FleetTrendPoint,
	in *fleetInputs,
	summary *FleetObservabilitySummary,
	acc *fleetOnlineAccum,
) FleetNodeRow {
	status := computeNodeStatusAt(&n, in.now)
	recordNodeStatusCount(summary, status)

	edgeStatus := normalizeEdgeStatus(n.EdgeStatus)
	critAlerts, warnAlerts := countActiveAlerts(in.eventsByNode[n.NodeID])
	res := extractNodeResourceSample(n.Name, status, in.latestSnapshots[n.NodeID], summary, acc)
	recordResourceAnomalyCounts(summary, res.cpu, res.mem, res.disk)

	segments, onlineBuckets, trackedBuckets := buildNodeUptimeSegments(n, status, in, trends)
	acc.onlineBuckets += onlineBuckets
	acc.trackedBuckets += trackedBuckets

	var uptimePtr *float64
	if trackedBuckets > 0 {
		uptimePtr = fleetFloatPtr((float64(onlineBuckets) / float64(trackedBuckets)) * percentFactor)
	}

	reqStats := extractNodeAccessStats(n.NodeID, in, summary, acc)
	currentRPS := float64(in.liveReqByNode[n.NodeID]) / fleetLiveRPSWindow.Seconds()
	summary.CurrentRPS += currentRPS

	healthAcc := in.recentHealthByNode[n.NodeID]
	var healthReq, healthRTTCount, healthOriginRTTCount int64
	if healthAcc != nil {
		healthReq = healthAcc.req
		healthRTTCount = healthAcc.rttCount
		healthOriginRTTCount = healthAcc.originRTTCount
	}
	healthSuccess, healthRTT, healthOriginRTT := computeAccessAverages(healthAcc)
	healthState, issueTags := classifyFleetNodeHealth(
		status, edgeStatus, critAlerts, warnAlerts,
		res.cpu, res.mem, res.disk, healthReq, healthSuccess,
		healthRTT, healthRTTCount, healthOriginRTT, healthOriginRTTCount,
	)
	recordHealthStateCount(summary, healthState)

	tags := in.tagsByNode[n.NodeID]
	if tags == nil {
		tags = []cpnode.TagSummary{}
	}

	return FleetNodeRow{
		ID:                  n.ID,
		NodeID:              n.NodeID,
		Name:                n.Name,
		IP:                  n.IP,
		GeoName:             n.GeoName,
		CurrentVersion:      n.CurrentVersion,
		Status:              status,
		EdgeStatus:          edgeStatus,
		HealthState:         healthState,
		LastSeenAt:          nodeViewLastSeenAt(&n),
		ActiveAlertCount:    critAlerts + warnAlerts,
		CriticalAlertCount:  critAlerts,
		WarningAlertCount:   warnAlerts,
		UptimePercent:       uptimePtr,
		UptimeSegments:      segments,
		UptimeTraffic:       in.trafficByNode[n.NodeID],
		RequestCount:        reqStats.reqCount,
		Status4xxCount:      reqStats.s4xxCount,
		Status5xxCount:      reqStats.s5xxCount,
		SuccessRatePercent:  reqStats.successRate,
		CurrentRPS:          currentRPS,
		RPSSparkline:        buildNodeRPSSparkline(in.trafficByNode[n.NodeID], in.spec.bucketSeconds),
		AvgRequestTimeMs:    reqStats.avgLat,
		P95RequestTimeMs:    reqStats.p95Lat,
		AvgTCPRTTMs:         reqStats.avgRTT,
		P95TCPRTTMs:         reqStats.p95RTT,
		AvgOriginTCPRTTMs:   reqStats.avgOriginRTT,
		P95OriginTCPRTTMs:   reqStats.p95OriginRTT,
		CPUUsagePercent:     res.cpu,
		MemoryUsagePercent:  res.mem,
		StorageUsagePercent: res.disk,
		NetIn:               res.netIn,
		NetOut:              res.netOut,
		TCPConnections:      res.tcp,
		UDPConnections:      res.udp,
		EdgeConnections:     n.EdgeConnections,
		IssueTags:           issueTags,
		Tags:                tags,
	}
}

type nodeResourceSample struct {
	cpu, mem, disk *float64
	netIn, netOut  *int64
	tcp, udp       *int
}

func extractNodeResourceSample(
	name, status string,
	snap *model.OpenFlareMetricSnapshot,
	summary *FleetObservabilitySummary,
	acc *fleetOnlineAccum,
) nodeResourceSample {
	if snap == nil || status == nodeStatusOffline {
		return nodeResourceSample{}
	}
	netIn, netOut := snap.NetIn, snap.NetOut
	tcp, udp := snap.TCPConnections, snap.UDPConnections
	out := nodeResourceSample{
		cpu:    fleetFloatPtr(snap.CPUUsagePercent),
		netIn:  &netIn,
		netOut: &netOut,
		tcp:    &tcp,
		udp:    &udp,
	}
	isOnline := status == nodeStatusOnline
	if isOnline {
		acc.cpuSum += snap.CPUUsagePercent
		acc.cpuCount++
		updatePeak(snap.CPUUsagePercent, name, &summary.PeakCPUPercent, &summary.PeakCPUNode)
	}
	if snap.MemoryTotalBytes > 0 {
		val := observability.Percentage(snap.MemoryUsedBytes, snap.MemoryTotalBytes)
		out.mem = fleetFloatPtr(val)
		if isOnline {
			acc.memSum += val
			acc.memCount++
			updatePeak(val, name, &summary.PeakMemoryPercent, &summary.PeakMemoryNode)
		}
	}
	if snap.StorageTotalBytes > 0 {
		val := observability.Percentage(snap.StorageUsedBytes, snap.StorageTotalBytes)
		out.disk = fleetFloatPtr(val)
		if isOnline {
			acc.diskSum += val
			acc.diskCount++
			updatePeak(val, name, &summary.PeakStoragePercent, &summary.PeakStorageNode)
		}
	}
	return out
}

func updatePeak(val float64, name string, peakVal **float64, peakName *string) {
	if *peakVal == nil || val > **peakVal {
		*peakVal = fleetFloatPtr(val)
		*peakName = name
	}
}

func recordNodeStatusCount(summary *FleetObservabilitySummary, status string) {
	switch status {
	case nodeStatusOnline:
		summary.OnlineNodes++
	case nodeStatusOffline:
		summary.OfflineNodes++
	case nodeStatusPending:
		summary.PendingNodes++
	case nodeStatusQuarantined:
		summary.QuarantinedNodes++
	}
}

func recordResourceAnomalyCounts(summary *FleetObservabilitySummary, cpu, mem, disk *float64) {
	highCPU := cpu != nil && *cpu >= fleetResourceWarningPct
	highMem := mem != nil && *mem >= fleetResourceWarningPct
	highDisk := disk != nil && *disk >= fleetResourceWarningPct
	if highCPU {
		summary.HighCPUNodes++
	}
	if highMem {
		summary.HighMemoryNodes++
	}
	if highDisk {
		summary.HighStorageNodes++
	}
	if highCPU || highMem || highDisk {
		summary.ResourceAnomalyNodes++
	}
}

func recordHealthStateCount(summary *FleetObservabilitySummary, state string) {
	switch state {
	case fleetHealthCritical, fleetHealthOffline:
		summary.CriticalNodes++
		summary.AnomalyNodes++
	case fleetHealthWarning:
		summary.WarningNodes++
		summary.AnomalyNodes++
	}
}

func countActiveAlerts(events []*model.OpenFlareHealthEvent) (int, int) {
	var crit, warn int
	for _, ev := range events {
		if ev == nil || ev.Status == healthEventStatusResolved {
			continue
		}
		switch ev.Severity {
		case "critical":
			crit++
		case "warning":
			warn++
		}
	}
	return crit, warn
}

const healthEventStatusResolved = "resolved"

func buildNodeUptimeSegments(
	n cpnode.OpenFlareNode,
	status string,
	in *fleetInputs,
	trends []FleetTrendPoint,
) ([]string, int, int) {
	nMetrics := in.metricByNode[n.NodeID]
	segments := make([]string, in.spec.bucketCount)
	var onlineBuckets, trackedBuckets int
	for i := range in.spec.bucketCount {
		epoch := in.startBucketEpoch + int64(i)*in.spec.bucketSeconds
		bucketEnd := epoch + in.spec.bucketSeconds
		if !n.CreatedAt.IsZero() && n.CreatedAt.Unix() > bucketEnd {
			segments[i] = fleetSegmentUntracked
			continue
		}
		if n.IsQuarantined() && n.QuarantinedAt != nil && bucketEnd >= n.QuarantinedAt.Unix() {
			segments[i] = fleetSegmentQuarantined
			continue
		}
		trackedBuckets++
		trends[i].TrackedNodes++
		mb, hasSample := nMetrics[epoch]
		if !hasSample && (i != in.spec.bucketCount-1 || status != nodeStatusOnline) {
			segments[i] = fleetSegmentOffline
			trends[i].HasOffline = true
			continue
		}
		onlineBuckets++
		trends[i].OnlineNodes++
		if bucketHasResourceWarning(mb) {
			segments[i] = fleetSegmentWarning
			trends[i].HasWarning = true
		} else {
			segments[i] = fleetSegmentOnline
		}
	}
	return segments, onlineBuckets, trackedBuckets
}

func bucketHasResourceWarning(mb analyticsmodel.NodeMetricPerformanceBucket) bool {
	if mb.CPUCount > 0 && mb.CPUSum/float64(mb.CPUCount) >= fleetResourceWarningPct {
		return true
	}
	if mb.MemoryRatioCount > 0 && mb.MemoryRatioSum/float64(mb.MemoryRatioCount) >= fleetResourceWarningPct {
		return true
	}
	return mb.StorageRatioCount > 0 && mb.StorageRatioSum/float64(mb.StorageRatioCount) >= fleetResourceWarningPct
}

type nodeAccessStats struct {
	reqCount, s4xxCount, s5xxCount int64
	rttCount, originRTTCount       int64
	successRate, avgLat, p95Lat    *float64
	avgRTT, p95RTT                 *float64
	avgOriginRTT, p95OriginRTT     *float64
}

func extractNodeAccessStats(
	nodeID string,
	in *fleetInputs,
	summary *FleetObservabilitySummary,
	acc *fleetOnlineAccum,
) nodeAccessStats {
	var out nodeAccessStats
	if p95, ok := in.quantiles.ByNode[nodeID]; ok {
		out.p95Lat = fleetFloatPtr(p95)
	}
	if p95, ok := in.quantiles.EdgeRTTByNode[nodeID]; ok {
		out.p95RTT = fleetFloatPtr(p95)
	}
	if p95, ok := in.quantiles.OriginRTTByNode[nodeID]; ok {
		out.p95OriginRTT = fleetFloatPtr(p95)
	}
	nAcc := in.accessByNode[nodeID]
	if nAcc == nil {
		return out
	}
	out.reqCount = nAcc.req
	out.s4xxCount = nAcc.s4xx
	out.s5xxCount = nAcc.s5xx
	out.rttCount = nAcc.rttCount
	out.originRTTCount = nAcc.originRTTCount
	summary.TotalRequests += nAcc.req
	summary.Status4xxCount += nAcc.s4xx
	summary.Status5xxCount += nAcc.s5xx
	acc.latSum += nAcc.latSum
	acc.latCount += nAcc.latCount
	acc.rttSum += nAcc.rttSum
	acc.rttCount += nAcc.rttCount
	acc.originRTTSum += nAcc.originRTTSum
	acc.originRTTCount += nAcc.originRTTCount
	out.successRate, out.avgRTT, out.avgOriginRTT = computeAccessAverages(nAcc)
	if nAcc.latCount > 0 {
		out.avgLat = fleetFloatPtr(nAcc.latSum / float64(nAcc.latCount))
	}
	return out
}

func computeAccessAverages(nAcc *fleetAccessAcc) (successRate, avgRTT, avgOriginRTT *float64) {
	if nAcc == nil {
		return nil, nil, nil
	}
	if nAcc.req > 0 {
		successRate = fleetFloatPtr((float64(nAcc.req-nAcc.s5xx) / float64(nAcc.req)) * percentFactor)
	}
	if nAcc.rttCount > 0 {
		avgRTT = fleetFloatPtr((nAcc.rttSum / float64(nAcc.rttCount)) / usPerMs)
	}
	if nAcc.originRTTCount > 0 {
		avgOriginRTT = fleetFloatPtr((nAcc.originRTTSum / float64(nAcc.originRTTCount)) / usPerMs)
	}
	return successRate, avgRTT, avgOriginRTT
}

func populateFleetTrends(view *FleetObservabilityView, in *fleetInputs) {
	for i := range view.Trends {
		epoch := in.startBucketEpoch + int64(i)*in.spec.bucketSeconds
		pt := &view.Trends[i]
		if acc := in.accessByBucket[epoch]; acc != nil {
			pt.RequestCount = acc.req
			pt.Status4xxCount = acc.s4xx
			pt.Status5xxCount = acc.s5xx
			pt.RPS = float64(acc.req) / float64(in.spec.bucketSeconds)
			view.Summary.PeakRPS = max(view.Summary.PeakRPS, pt.RPS)
			if acc.req > 0 {
				pt.SuccessRatePercent = fleetFloatPtr((float64(acc.req-acc.s5xx) / float64(acc.req)) * percentFactor)
				pt.Error5xxPercent = fleetFloatPtr((float64(acc.s5xx) / float64(acc.req)) * percentFactor)
				pt.Error4xxPercent = fleetFloatPtr((float64(acc.s4xx) / float64(acc.req)) * percentFactor)
			}
			if acc.latCount > 0 {
				pt.AvgRequestTimeMs = fleetFloatPtr(acc.latSum / float64(acc.latCount))
			}
			if acc.rttCount > 0 {
				pt.AvgTCPRTTMs = fleetFloatPtr((acc.rttSum / float64(acc.rttCount)) / usPerMs)
			}
			if acc.originRTTCount > 0 {
				pt.AvgOriginTCPRTTMs = fleetFloatPtr((acc.originRTTSum / float64(acc.originRTTCount)) / usPerMs)
			}
		}
		if p95, ok := in.quantiles.ByBucket[epoch]; ok {
			pt.P95RequestTimeMs = fleetFloatPtr(p95)
		}
		if p95, ok := in.quantiles.EdgeRTTByBucket[epoch]; ok {
			pt.P95TCPRTTMs = fleetFloatPtr(p95)
		}
		if p95, ok := in.quantiles.OriginRTTByBucket[epoch]; ok {
			pt.P95OriginTCPRTTMs = fleetFloatPtr(p95)
		}
		if rAcc := in.resByBucket[epoch]; rAcc != nil {
			if rAcc.cpuCount > 0 {
				pt.AvgCPUPercent = fleetFloatPtr(rAcc.cpuSum / float64(rAcc.cpuCount))
			}
			if rAcc.memCount > 0 {
				pt.AvgMemoryPercent = fleetFloatPtr(rAcc.memSum / float64(rAcc.memCount))
			}
			if rAcc.dskCount > 0 {
				pt.AvgStoragePercent = fleetFloatPtr(rAcc.dskSum / float64(rAcc.dskCount))
			}
		}
	}
	view.Summary.PeakRPS = max(view.Summary.PeakRPS, view.Summary.CurrentRPS)
}

func finalizeFleetSummary(summary *FleetObservabilitySummary, in *fleetInputs, acc *fleetOnlineAccum) {
	if acc.trackedBuckets > 0 {
		summary.UptimePercent = fleetFloatPtr((float64(acc.onlineBuckets) / float64(acc.trackedBuckets)) * percentFactor)
	}
	if summary.TotalRequests > 0 {
		summary.SuccessRatePercent = fleetFloatPtr((float64(summary.TotalRequests-summary.Status5xxCount) / float64(summary.TotalRequests)) * percentFactor)
	}
	if acc.latCount > 0 {
		summary.AvgRequestTimeMs = fleetFloatPtr(acc.latSum / float64(acc.latCount))
	}
	if acc.rttCount > 0 {
		summary.AvgTCPRTTMs = fleetFloatPtr((acc.rttSum / float64(acc.rttCount)) / usPerMs)
	}
	if acc.originRTTCount > 0 {
		summary.AvgOriginTCPRTTMs = fleetFloatPtr((acc.originRTTSum / float64(acc.originRTTCount)) / usPerMs)
	}
	if in.geoFilter == "" {
		if in.quantiles.Overall != nil {
			summary.P95RequestTimeMs = fleetFloatPtr(*in.quantiles.Overall)
		}
		if in.quantiles.EdgeRTTOverall != nil {
			summary.P95TCPRTTMs = fleetFloatPtr(*in.quantiles.EdgeRTTOverall)
		}
		if in.quantiles.OriginRTTOverall != nil {
			summary.P95OriginTCPRTTMs = fleetFloatPtr(*in.quantiles.OriginRTTOverall)
		}
	}
	if acc.cpuCount > 0 {
		summary.AvgCPUPercent = fleetFloatPtr(acc.cpuSum / float64(acc.cpuCount))
	}
	if acc.memCount > 0 {
		summary.AvgMemoryPercent = fleetFloatPtr(acc.memSum / float64(acc.memCount))
	}
	if acc.diskCount > 0 {
		summary.AvgStoragePercent = fleetFloatPtr(acc.diskSum / float64(acc.diskCount))
	}
}

func fleetFloatPtr(v float64) *float64 {
	return &v
}

func filterEdgeNodesForFleet(allNodes []cpnode.OpenFlareNode, geoFilter string) ([]cpnode.OpenFlareNode, []string, []cpnode.OpenFlareNode) {
	edgeNodes := make([]cpnode.OpenFlareNode, 0, len(allNodes))
	geoSet := make(map[string]struct{})
	scoped := make([]cpnode.OpenFlareNode, 0, len(allNodes))
	for _, n := range allNodes {
		if normalizeNodeType(n.NodeType) != nodeTypeEdgeNode {
			continue
		}
		edgeNodes = append(edgeNodes, n)
		geo := strings.TrimSpace(n.GeoName)
		if geo != "" {
			geoSet[geo] = struct{}{}
		}
		if geoFilter == "" || geo == geoFilter {
			scoped = append(scoped, n)
		}
	}
	geos := make([]string, 0, len(geoSet))
	for geo := range geoSet {
		geos = append(geos, geo)
	}
	sort.Strings(geos)
	return edgeNodes, geos, scoped
}

func buildNodeRPSSparkline(traffic []FleetNodeTraffic, bucketSeconds int64) []float64 {
	recent := traffic[max(0, len(traffic)-fleetRPSSparklinePoints):]
	out := make([]float64, len(recent))
	for i, point := range recent {
		out[i] = float64(point.RequestCount) / float64(bucketSeconds)
	}
	return out
}

func classifyFleetNodeHealth(
	status, edgeStatus string,
	critAlerts, warnAlerts int,
	cpu, mem, disk *float64,
	reqCount int64,
	successRate *float64,
	edgeRTT *float64,
	edgeRTTCount int64,
	originRTT *float64,
	originRTTCount int64,
) (string, []string) {
	switch status {
	case nodeStatusOffline:
		return fleetHealthOffline, []string{"offline"}
	case nodeStatusQuarantined:
		return fleetHealthQuarantined, []string{"quarantined"}
	case nodeStatusPending:
		return fleetHealthPending, []string{}
	}

	issues := make([]string, 0)
	isCrit := critAlerts > 0 || edgeStatus == edgeStatusUnhealthy
	isWarn := warnAlerts > 0
	if edgeStatus == edgeStatusUnhealthy {
		issues = append(issues, "edge_unhealthy")
	}
	resources := []struct {
		val        *float64
		crit, warn string
	}{
		{cpu, "cpu_critical", "cpu_warning"},
		{mem, "memory_critical", "memory_warning"},
		{disk, "storage_critical", "storage_warning"},
	}
	for _, r := range resources {
		crit, warn, tag := evalThresholdTag(r.val, r.crit, r.warn)
		isCrit = isCrit || crit
		isWarn = isWarn || warn
		if tag != "" {
			issues = append(issues, tag)
		}
	}
	if reqCount >= fleetMinRequestsForRate && successRate != nil {
		if *successRate < fleetSuccessRateCritPct {
			isCrit = true
			issues = append(issues, "error_rate_critical")
		} else if *successRate < fleetSuccessRateSLOPct {
			isWarn = true
			issues = append(issues, "error_rate_warning")
		}
	}
	if fleetLatencyHigh(edgeRTT, edgeRTTCount) || fleetLatencyHigh(originRTT, originRTTCount) {
		isWarn = true
		issues = append(issues, "latency_high")
	}
	if isCrit {
		return fleetHealthCritical, issues
	}
	if isWarn {
		return fleetHealthWarning, issues
	}
	return fleetHealthHealthy, issues
}

func fleetLatencyHigh(rtt *float64, count int64) bool {
	return count >= fleetMinRequestsForRate && rtt != nil && *rtt > fleetLatencyWarnMs
}

func evalThresholdTag(val *float64, critTag, warnTag string) (bool, bool, string) {
	if val == nil {
		return false, false, ""
	}
	if *val >= fleetResourceCriticalPct {
		return true, false, critTag
	}
	if *val >= fleetResourceWarningPct {
		return false, true, warnTag
	}
	return false, false, ""
}

func fleetHealthRank(state string) int {
	switch state {
	case fleetHealthOffline:
		return fleetRankOffline
	case fleetHealthCritical:
		return fleetRankCritical
	case fleetHealthWarning:
		return fleetRankWarning
	case fleetHealthQuarantined:
		return fleetRankQuarantined
	case fleetHealthPending:
		return fleetRankPending
	default:
		return 0
	}
}

func sortFleetNodeRows(rows []FleetNodeRow) {
	sort.Slice(rows, func(i, j int) bool {
		ri, rj := fleetHealthRank(rows[i].HealthState), fleetHealthRank(rows[j].HealthState)
		if ri != rj {
			return ri > rj
		}
		if rows[i].ActiveAlertCount != rows[j].ActiveAlertCount {
			return rows[i].ActiveAlertCount > rows[j].ActiveAlertCount
		}
		if rows[i].CurrentRPS != rows[j].CurrentRPS {
			return rows[i].CurrentRPS > rows[j].CurrentRPS
		}
		return rows[i].Name < rows[j].Name
	})
}
