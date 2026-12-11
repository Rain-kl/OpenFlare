// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"sort"
	"strings"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/pkg/logger"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

const observabilityTrendBuckets = 24
const unknownTrendNodeKey = "__unknown__"

const (
	healthEventStatusActive   = "active"
	healthEventStatusResolved = "resolved"
	healthSeverityCritical    = "critical"
	healthSeverityWarning     = "warning"
	percentageMultiplier      = 100
	sortOrderAsc              = "asc"
)

// DistributionItem is a key/value distribution entry.
type DistributionItem struct {
	Key   string `json:"key"`
	Value int64  `json:"value"`
}

// TrafficDistributions groups traffic distribution charts.
type TrafficDistributions struct {
	StatusCodes     []DistributionItem `json:"status_codes"`
	TopDomains      []DistributionItem `json:"top_domains"`
	SourceCountries []DistributionItem `json:"source_countries"`
}

// NodeMetricSnapshotView is a Komari-aligned metric snapshot enriched with latest edge connections.
type NodeMetricSnapshotView struct {
	ID                uint      `json:"id,omitempty"`
	NodeID            string    `json:"node_id,omitempty"`
	CapturedAt        time.Time `json:"captured_at"`
	CPUUsagePercent   float64   `json:"cpu_usage_percent"`
	GPUUsagePercent   float64   `json:"gpu_usage_percent"`
	MemoryUsedBytes   int64     `json:"memory_used_bytes"`
	MemoryTotalBytes  int64     `json:"memory_total_bytes"`
	SwapUsedBytes     int64     `json:"swap_used_bytes"`
	SwapTotalBytes    int64     `json:"swap_total_bytes"`
	Load1             float64   `json:"load1"`
	Load5             float64   `json:"load5"`
	Load15            float64   `json:"load15"`
	Temp              float64   `json:"temp"`
	StorageUsedBytes  int64     `json:"storage_used_bytes"`
	StorageTotalBytes int64     `json:"storage_total_bytes"`
	DiskReadBytes     int64     `json:"disk_read_bytes"`
	DiskWriteBytes    int64     `json:"disk_write_bytes"`
	NetIn             int64     `json:"net_in"`
	NetOut            int64     `json:"net_out"`
	NetTotalUp        int64     `json:"net_total_up"`
	NetTotalDown      int64     `json:"net_total_down"`
	ProcessCount      int       `json:"process_count"`
	TCPConnections    int       `json:"tcp_connections"`
	UDPConnections    int       `json:"udp_connections"`
	UptimeSeconds     int64     `json:"uptime_seconds"`
	EdgeConnections   int64     `json:"edge_connections"`
}

// TrafficWindowSummary summarizes a traffic reporting window.
type TrafficWindowSummary struct {
	WindowStartedAt    time.Time `json:"window_started_at"`
	WindowEndedAt      time.Time `json:"window_ended_at"`
	RequestCount       int64     `json:"request_count"`
	UniqueVisitorCount int64     `json:"unique_visitor_count"`
	ErrorCount         int64     `json:"error_count"`
	EstimatedQPS       float64   `json:"estimated_qps"`
	ErrorRatePercent   float64   `json:"error_rate_percent"`
}

// HealthSummary summarizes node health alerts and risks.
type HealthSummary struct {
	ActiveAlerts    int  `json:"active_alerts"`
	CriticalAlerts  int  `json:"critical_alerts"`
	WarningAlerts   int  `json:"warning_alerts"`
	InfoAlerts      int  `json:"info_alerts"`
	ResolvedAlerts  int  `json:"resolved_alerts"`
	HasCapacityRisk bool `json:"has_capacity_risk"`
	HasTrafficRisk  bool `json:"has_traffic_risk"`
	HasRuntimeRisk  bool `json:"has_runtime_risk"`
}

// TrafficTrendPoint is a traffic trend bucket.
type TrafficTrendPoint struct {
	BucketStartedAt    time.Time `json:"bucket_started_at"`
	RequestCount       int64     `json:"request_count"`
	ErrorCount         int64     `json:"error_count"`
	UniqueVisitorCount int64     `json:"unique_visitor_count"`
	Status2xxCount     int64     `json:"status_2xx_count"`
	Status4xxCount     int64     `json:"status_4xx_count"`
	Status5xxCount     int64     `json:"status_5xx_count"`
}

// CapacityTrendPoint is a capacity trend bucket.
type CapacityTrendPoint struct {
	BucketStartedAt           time.Time `json:"bucket_started_at"`
	AverageCPUUsagePercent    float64   `json:"average_cpu_usage_percent"`
	AverageMemoryUsagePercent float64   `json:"average_memory_usage_percent"`
	ReportedNodes             int       `json:"reported_nodes"`
}

// NetworkTrendPoint is a business-byte trend bucket from access logs (L1).
// Host NIC trends are intentionally not exposed.
type NetworkTrendPoint struct {
	BucketStartedAt time.Time `json:"bucket_started_at"`
	BytesReceived   int64     `json:"bytes_received"` // sum(request_length)
	BytesProvided   int64     `json:"bytes_provided"` // sum(bytes_sent)
	ReportedNodes   int       `json:"reported_nodes"`
}

// DiskIOTrendPoint is a disk IO trend bucket.
type DiskIOTrendPoint struct {
	BucketStartedAt time.Time `json:"bucket_started_at"`
	DiskReadBytes   int64     `json:"disk_read_bytes"`
	DiskWriteBytes  int64     `json:"disk_write_bytes"`
	ReportedNodes   int       `json:"reported_nodes"`
}

type distributionAccumulator map[string]int64

type capacityTrendAccumulator struct {
	cpuSum   float64
	cpuCount int
	memSum   float64
	memCount int
	nodes    map[string]struct{}
}

type snapshotTrendAccumulator struct {
	nodes map[string]struct{}
}

type diskCounterState struct {
	read  int64
	write int64
	seen  bool
}

func buildTrafficWindowSummaryFromAccessLogs(
	ctx context.Context,
	nodeID string,
	since, until time.Time,
) *TrafficWindowSummary {
	row, err := cpobs.TrafficSummaryAccessLogs(ctx, model.OpenFlareAccessLogQuery{
		NodeID: nodeID,
		Since:  since,
		Until:  until,
	})
	if err != nil || row.RequestCount <= 0 {
		return nil
	}
	summary := &TrafficWindowSummary{
		WindowStartedAt:    since.UTC(),
		WindowEndedAt:      until.UTC(),
		RequestCount:       row.RequestCount,
		UniqueVisitorCount: row.UniqueIPCount,
		ErrorCount:         row.ErrorCount,
	}
	if duration := until.Sub(since).Seconds(); duration > 0 {
		summary.EstimatedQPS = float64(row.RequestCount) / duration
	}
	if row.RequestCount > 0 {
		summary.ErrorRatePercent = (float64(row.ErrorCount) / float64(row.RequestCount)) * 100
	}
	return summary
}

// BuildMetricSnapshotViews converts metric snapshots for API responses and attaches edgeConnections to the latest snapshot.
func BuildMetricSnapshotViews(
	snapshots []*model.OpenFlareMetricSnapshot,
	edgeConnections int64,
) []*NodeMetricSnapshotView {
	if len(snapshots) == 0 {
		return []*NodeMetricSnapshotView{}
	}
	views := make([]*NodeMetricSnapshotView, 0, len(snapshots))
	latestIdx := -1
	var latestTime time.Time
	for _, snapshot := range snapshots {
		if snapshot == nil {
			continue
		}
		view := &NodeMetricSnapshotView{
			ID:                snapshot.ID,
			NodeID:            snapshot.NodeID,
			CapturedAt:        snapshot.CapturedAt,
			CPUUsagePercent:   snapshot.CPUUsagePercent,
			GPUUsagePercent:   snapshot.GPUUsagePercent,
			MemoryUsedBytes:   snapshot.MemoryUsedBytes,
			MemoryTotalBytes:  snapshot.MemoryTotalBytes,
			SwapUsedBytes:     snapshot.SwapUsedBytes,
			SwapTotalBytes:    snapshot.SwapTotalBytes,
			Load1:             snapshot.Load1,
			Load5:             snapshot.Load5,
			Load15:            snapshot.Load15,
			Temp:              snapshot.Temp,
			StorageUsedBytes:  snapshot.StorageUsedBytes,
			StorageTotalBytes: snapshot.StorageTotalBytes,
			DiskReadBytes:     snapshot.DiskReadBytes,
			DiskWriteBytes:    snapshot.DiskWriteBytes,
			NetIn:             snapshot.NetIn,
			NetOut:            snapshot.NetOut,
			NetTotalUp:        snapshot.NetworkTxBytes,
			NetTotalDown:      snapshot.NetworkRxBytes,
			ProcessCount:      snapshot.ProcessCount,
			TCPConnections:    snapshot.TCPConnections,
			UDPConnections:    snapshot.UDPConnections,
			UptimeSeconds:     snapshot.UptimeSeconds,
		}
		if latestIdx == -1 || !snapshot.CapturedAt.Before(latestTime) {
			latestIdx = len(views)
			latestTime = snapshot.CapturedAt
		}
		views = append(views, view)
	}
	if latestIdx >= 0 && edgeConnections > 0 {
		views[latestIdx].EdgeConnections = edgeConnections
	}
	return views
}

// BuildTrafficDistributionsFromAccessLogs builds distributions for a node or all nodes if nodeID is empty.
func BuildTrafficDistributionsFromAccessLogs(
	ctx context.Context,
	nodeID string,
	since, until time.Time,
	limit int,
	accessLogRegions []*model.OpenFlareAccessLogRegionCount,
) TrafficDistributions {
	statusCodes := make(distributionAccumulator)
	topDomains := make(distributionAccumulator)

	query := model.OpenFlareAccessLogQuery{NodeID: nodeID, Since: since, Until: until}
	if statusRows, err := cpobs.ValueCountsAccessLogs(ctx, query, "status_code", limit); err == nil {
		for _, row := range statusRows {
			if strings.TrimSpace(row.Value) == "" || row.Count <= 0 {
				continue
			}
			statusCodes[row.Value] = row.Count
		}
	}
	if hostRows, err := cpobs.ValueCountsAccessLogs(ctx, query, "host", limit); err == nil {
		for _, row := range hostRows {
			if strings.TrimSpace(row.Value) == "" || row.Count <= 0 {
				continue
			}
			topDomains[row.Value] = row.Count
		}
	}

	sourceCountries := make(distributionAccumulator)
	for _, item := range accessLogRegions {
		if item == nil || strings.TrimSpace(item.Region) == "" || item.Count <= 0 {
			continue
		}
		sourceCountries[item.Region] = item.Count
	}
	return TrafficDistributions{
		StatusCodes:     toDistributionItems(statusCodes, limit),
		TopDomains:      toDistributionItems(topDomains, limit),
		SourceCountries: toDistributionItems(sourceCountries, limit),
	}
}

func buildHealthSummary(
	snapshot *model.OpenFlareMetricSnapshot,
	traffic *TrafficWindowSummary,
	events []*model.OpenFlareHealthEvent,
) HealthSummary {
	summary := HealthSummary{}
	for _, event := range events {
		if event == nil {
			continue
		}
		if event.Status == healthEventStatusResolved {
			summary.ResolvedAlerts++
			continue
		}
		summary.ActiveAlerts++
		switch event.Severity {
		case healthSeverityCritical:
			summary.CriticalAlerts++
		case healthSeverityWarning:
			summary.WarningAlerts++
		default:
			summary.InfoAlerts++
		}
	}
	if snapshot != nil {
		memoryUsage := Percentage(snapshot.MemoryUsedBytes, snapshot.MemoryTotalBytes)
		storageUsage := Percentage(snapshot.StorageUsedBytes, snapshot.StorageTotalBytes)
		summary.HasCapacityRisk = snapshot.CPUUsagePercent >= 80 || memoryUsage >= 85 || storageUsage >= 85
	}
	if traffic != nil && traffic.RequestCount >= 100 {
		summary.HasTrafficRisk = (float64(traffic.ErrorCount) / float64(traffic.RequestCount)) >= 0.05
	}
	summary.HasRuntimeRisk = summary.ActiveAlerts > 0 || summary.HasCapacityRisk || summary.HasTrafficRisk
	return summary
}

// BuildNodeTrends builds 24h trend series.
// Business traffic (requests/errors and provided/received bytes) comes from access logs.
// Host capacity/disk come from metric snapshots (hourly when available). Host NIC is not tracked.
func BuildNodeTrends(
	ctx context.Context,
	now time.Time,
	nodeID string,
	snapshots []*model.OpenFlareMetricSnapshot,
) NodeTrends {
	trendSince := now.Add(-24 * time.Hour)

	trafficTrend, networkTrend := buildAccessLogTrends(ctx, now, nodeID, trendSince)
	var capacityTrend []CapacityTrendPoint
	var diskIOTrend []DiskIOTrendPoint

	metricHourly, metricErr := cpobs.ListMetricHourlySince(ctx, nodeID, trendSince)
	if metricErr == nil && len(metricHourly) > 0 {
		capacityTrend = BuildCapacityTrendPointsFromHourly(now, metricHourly)
		diskIOTrend = BuildDiskIOTrendPointsFromHourly(now, metricHourly)
	} else {
		capacityTrend = BuildCapacityTrendPoints(now, snapshots)
		diskIOTrend = BuildDiskIOTrendPoints(now, snapshots)
	}

	return NodeTrends{
		Traffic24h:  trafficTrend,
		Capacity24h: capacityTrend,
		Network24h:  networkTrend,
		DiskIO24h:   diskIOTrend,
	}
}

// buildAccessLogTrends shares one raw bucket query across request counts and
// fallback network totals. Prefer the hourly rollup for network bytes.
func buildAccessLogTrends(ctx context.Context, now time.Time, nodeID string, since time.Time) ([]TrafficTrendPoint, []NetworkTrendPoint) {
	start := trendWindowStart(now)
	traffic := make([]TrafficTrendPoint, observabilityTrendBuckets)
	network := make([]NetworkTrendPoint, observabilityTrendBuckets)
	buckets, err := cpobs.ListAccessLogBuckets(ctx, model.OpenFlareAccessLogBucketQuery{
		NodeID:      nodeID,
		Since:       since,
		Until:       now,
		FoldMinutes: 60,
		SortBy:      defaultAccessLogSortBy,
		SortOrder:   sortOrderAsc,
	})
	if err != nil && ctx.Err() == nil {
		logger.ErrorF(ctx, "[Observability] load request trend buckets: %v", err)
	}
	byEpoch := make(map[int64]*model.OpenFlareAccessLogBucketRow, len(buckets))
	for _, row := range buckets {
		if row != nil {
			byEpoch[row.BucketEpoch] = row
		}
	}
	hourly, err := analyticsListAccessLogHourlyBytes(ctx, nodeID, since)
	if err != nil && ctx.Err() == nil {
		logger.ErrorF(ctx, "[Observability] load hourly network totals: %v", err)
	}
	for index := range traffic {
		at := start.Add(time.Duration(index) * time.Hour)
		epoch := at.Unix()
		traffic[index].BucketStartedAt = at
		network[index].BucketStartedAt = at
		if row := byEpoch[epoch]; row != nil {
			traffic[index].RequestCount = row.RequestCount
			traffic[index].ErrorCount = row.ServerErrorCount
			traffic[index].UniqueVisitorCount = row.UniqueIPCount
			traffic[index].Status2xxCount = row.Status2xxCount
			traffic[index].Status4xxCount = row.Status4xxCount
			traffic[index].Status5xxCount = row.Status5xxCount
			if len(hourly) == 0 {
				network[index].BytesProvided = row.BytesSent
				network[index].BytesReceived = row.RequestLength
			}
		}
		if totals, ok := hourly[epoch]; ok {
			network[index].BytesProvided = totals.provided
			network[index].BytesReceived = totals.received
		}
	}
	return traffic, network
}

type accessLogHourBytes struct {
	provided int64
	received int64
}

func analyticsListAccessLogHourlyBytes(ctx context.Context, nodeID string, since time.Time) (map[int64]accessLogHourBytes, error) {
	rows, err := cpobs.ListAccessLogHourlySince(ctx, nodeID, since)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]accessLogHourBytes)
	for _, row := range rows {
		if row == nil {
			continue
		}
		key := row.Hour.UTC().Truncate(time.Hour).Unix()
		cur := out[key]
		cur.provided += row.BytesSent
		cur.received += row.RequestLength
		out[key] = cur
	}
	return out, nil
}

// BuildTrafficTrendPointsFromHourly builds 24h traffic trend buckets from hourly rollups.
// UniqueVisitorCount is left at 0: hourly UV is not summed (use TrafficSummary for exact UV).
func BuildTrafficTrendPointsFromHourly(now time.Time, hourly []*model.OpenFlareTrafficHourly) []TrafficTrendPoint {
	start := trendWindowStart(now)
	points := make([]TrafficTrendPoint, observabilityTrendBuckets)
	for index := range points {
		points[index].BucketStartedAt = start.Add(time.Duration(index) * time.Hour)
	}
	for _, row := range hourly {
		if row == nil {
			continue
		}
		index, ok := trendBucketIndex(row.Hour, start)
		if !ok {
			continue
		}
		points[index].RequestCount += row.RequestCount
		points[index].ErrorCount += row.ErrorCount
	}
	return points
}

// BuildCapacityTrendPoints builds 24h capacity trend buckets.
func BuildCapacityTrendPoints(now time.Time, snapshots []*model.OpenFlareMetricSnapshot) []CapacityTrendPoint {
	start := trendWindowStart(now)
	points := make([]CapacityTrendPoint, observabilityTrendBuckets)
	accumulators := make([]capacityTrendAccumulator, observabilityTrendBuckets)
	for index := range points {
		points[index].BucketStartedAt = start.Add(time.Duration(index) * time.Hour)
		accumulators[index].nodes = make(map[string]struct{})
	}
	for _, snapshot := range snapshots {
		index, ok := trendBucketIndex(snapshot.CapturedAt, start)
		if !ok {
			continue
		}
		accumulators[index].cpuSum += snapshot.CPUUsagePercent
		accumulators[index].cpuCount++
		if usage, known := MemoryUsageSample(snapshot); known {
			accumulators[index].memSum += usage
			accumulators[index].memCount++
		}
		if snapshot.NodeID != "" {
			accumulators[index].nodes[snapshot.NodeID] = struct{}{}
		}
	}
	for index := range points {
		if accumulators[index].cpuCount > 0 {
			points[index].AverageCPUUsagePercent = accumulators[index].cpuSum / float64(accumulators[index].cpuCount)
		}
		if accumulators[index].memCount > 0 {
			points[index].AverageMemoryUsagePercent = accumulators[index].memSum / float64(accumulators[index].memCount)
		}
		points[index].ReportedNodes = len(accumulators[index].nodes)
	}
	return points
}

// BuildCapacityTrendPointsFromHourly builds 24h capacity trend buckets from hourly aggregates.
func BuildCapacityTrendPointsFromHourly(now time.Time, hourly []*model.OpenFlareMetricHourly) []CapacityTrendPoint {
	start := trendWindowStart(now)
	points := make([]CapacityTrendPoint, observabilityTrendBuckets)
	for index := range points {
		points[index].BucketStartedAt = start.Add(time.Duration(index) * time.Hour)
	}
	for _, row := range hourly {
		if row == nil {
			continue
		}
		index, ok := trendBucketIndex(row.Hour, start)
		if !ok {
			continue
		}
		points[index].AverageCPUUsagePercent = row.AverageCPUUsagePercent
		points[index].AverageMemoryUsagePercent = row.AverageMemoryUsagePercent
		points[index].ReportedNodes = row.ReportedNodes
	}
	return points
}

// BuildDiskIOTrendPoints builds 24h disk IO trend buckets.
func BuildDiskIOTrendPoints(now time.Time, snapshots []*model.OpenFlareMetricSnapshot) []DiskIOTrendPoint {
	start := trendWindowStart(now)
	points := make([]DiskIOTrendPoint, observabilityTrendBuckets)
	accumulators := make([]snapshotTrendAccumulator, observabilityTrendBuckets)
	for index := range points {
		points[index].BucketStartedAt = start.Add(time.Duration(index) * time.Hour)
		accumulators[index].nodes = make(map[string]struct{})
	}
	sort.Slice(snapshots, func(i int, j int) bool {
		if snapshots[i].CapturedAt.Equal(snapshots[j].CapturedAt) {
			return snapshots[i].NodeID < snapshots[j].NodeID
		}
		return snapshots[i].CapturedAt.Before(snapshots[j].CapturedAt)
	})
	previousByNode := make(map[string]diskCounterState, len(snapshots))
	for _, snapshot := range snapshots {
		nodeKey := snapshot.NodeID
		if nodeKey == "" {
			nodeKey = unknownTrendNodeKey
		}
		previous := previousByNode[nodeKey]
		previousByNode[nodeKey] = diskCounterState{
			read:  snapshot.DiskReadBytes,
			write: snapshot.DiskWriteBytes,
			seen:  true,
		}
		if !previous.seen {
			continue
		}
		index, ok := trendBucketIndex(snapshot.CapturedAt, start)
		if !ok {
			continue
		}
		points[index].DiskReadBytes += nonNegativeDelta(snapshot.DiskReadBytes, previous.read)
		points[index].DiskWriteBytes += nonNegativeDelta(snapshot.DiskWriteBytes, previous.write)
		if snapshot.NodeID != "" {
			accumulators[index].nodes[snapshot.NodeID] = struct{}{}
		}
	}
	for index := range points {
		points[index].ReportedNodes = len(accumulators[index].nodes)
	}
	return points
}

// BuildDiskIOTrendPointsFromHourly builds 24h disk IO trend buckets from hourly aggregates.
func BuildDiskIOTrendPointsFromHourly(now time.Time, hourly []*model.OpenFlareMetricHourly) []DiskIOTrendPoint {
	start := trendWindowStart(now)
	points := make([]DiskIOTrendPoint, observabilityTrendBuckets)
	for index := range points {
		points[index].BucketStartedAt = start.Add(time.Duration(index) * time.Hour)
	}
	for _, row := range hourly {
		if row == nil {
			continue
		}
		index, ok := trendBucketIndex(row.Hour, start)
		if !ok {
			continue
		}
		points[index].DiskReadBytes += row.DiskReadBytes
		points[index].DiskWriteBytes += row.DiskWriteBytes
		points[index].ReportedNodes = row.ReportedNodes
	}
	return points
}

func nonNegativeDelta(current int64, previous int64) int64 {
	delta := current - previous
	if delta < 0 {
		return 0
	}
	return delta
}

func latestMetricSnapshot(snapshots []*model.OpenFlareMetricSnapshot) *model.OpenFlareMetricSnapshot {
	var latest *model.OpenFlareMetricSnapshot
	for _, snapshot := range snapshots {
		if snapshot == nil {
			continue
		}
		if latest == nil || snapshot.CapturedAt.After(latest.CapturedAt) {
			latest = snapshot
		}
	}
	return latest
}

// LatestMetricSnapshotsByNode returns the latest snapshot per node.
func LatestMetricSnapshotsByNode(snapshots []*model.OpenFlareMetricSnapshot) map[string]*model.OpenFlareMetricSnapshot {
	result := make(map[string]*model.OpenFlareMetricSnapshot, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot == nil || snapshot.NodeID == "" {
			continue
		}
		if existing, ok := result[snapshot.NodeID]; ok && !snapshot.CapturedAt.After(existing.CapturedAt) {
			continue
		}
		result[snapshot.NodeID] = snapshot
	}
	return result
}

// ActiveHealthEventsByNode groups active health events by node id.
func ActiveHealthEventsByNode(events []*model.OpenFlareHealthEvent) map[string][]*model.OpenFlareHealthEvent {
	result := make(map[string][]*model.OpenFlareHealthEvent)
	for _, event := range events {
		if event == nil || event.NodeID == "" {
			continue
		}
		result[event.NodeID] = append(result[event.NodeID], event)
	}
	return result
}

// MemoryUsageSample reports the ratio and whether the snapshot supplied its denominator.
// Stored node metrics use this positive-total predicate; zero used bytes is a real sample.
func MemoryUsageSample(snapshot *model.OpenFlareMetricSnapshot) (float64, bool) {
	return Percentage(snapshot.MemoryUsedBytes, snapshot.MemoryTotalBytes), snapshot.MemoryTotalBytes > 0
}

// Percentage returns used/total as a percentage.
func Percentage(used int64, total int64) float64 {
	if used <= 0 || total <= 0 {
		return 0
	}
	return (float64(used) / float64(total)) * percentageMultiplier
}

func toDistributionItems(values distributionAccumulator, limit int) []DistributionItem {
	if len(values) == 0 {
		return []DistributionItem{}
	}
	items := make([]DistributionItem, 0, len(values))
	for key, value := range values {
		if strings.TrimSpace(key) == "" || value <= 0 {
			continue
		}
		items = append(items, DistributionItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i int, j int) bool {
		if items[i].Value == items[j].Value {
			return items[i].Key < items[j].Key
		}
		return items[i].Value > items[j].Value
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func trendWindowStart(now time.Time) time.Time {
	return now.Truncate(time.Hour).Add(-(observabilityTrendBuckets - 1) * time.Hour)
}

func trendBucketIndex(timestamp time.Time, start time.Time) (int, bool) {
	if timestamp.Before(start) {
		return 0, false
	}
	delta := timestamp.Sub(start)
	index := int(delta / time.Hour)
	if index < 0 || index >= observabilityTrendBuckets {
		return 0, false
	}
	return index, true
}
