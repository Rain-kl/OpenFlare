// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

func TestBuildTrafficTrendPointsFromHourlyBucketsByHour(t *testing.T) {
	now := time.Date(2026, 7, 2, 15, 30, 0, 0, time.UTC)
	hourly := []*model.OpenFlareTrafficHourly{
		{
			NodeID:             "node-a",
			Hour:               now.Add(-2 * time.Hour).Truncate(time.Hour),
			RequestCount:       12,
			ErrorCount:         1,
			UniqueVisitorCount: 4,
		},
	}
	points := BuildTrafficTrendPointsFromHourly(now, hourly)
	if len(points) != observabilityTrendBuckets {
		t.Fatalf("BuildTrafficTrendPointsFromHourly() len = %d, want %d", len(points), observabilityTrendBuckets)
	}
	// Hourly UV must not be summed into trend points.
	for _, point := range points {
		if point.UniqueVisitorCount != 0 {
			t.Fatalf("UniqueVisitorCount = %d, want 0 on hourly path", point.UniqueVisitorCount)
		}
	}
	index, ok := trendBucketIndex(now.Add(-2*time.Hour).Truncate(time.Hour), trendWindowStart(now))
	if !ok {
		t.Fatal("expected valid bucket index")
	}
	if points[index].RequestCount != 12 {
		t.Fatalf("request_count = %d, want 12", points[index].RequestCount)
	}
	if points[index].ErrorCount != 1 {
		t.Fatalf("error_count = %d, want 1", points[index].ErrorCount)
	}
}

func TestBuildMetricSnapshotViewsAttachesLatestConnections(t *testing.T) {
	t.Parallel()

	capturedAt := time.Date(2026, 6, 19, 12, 0, 0, 0, time.UTC)
	snapshots := []*model.OpenFlareMetricSnapshot{
		{
			ID:              1,
			NodeID:          "node-a",
			CapturedAt:      capturedAt.Add(-time.Minute),
			CPUUsagePercent: 10.0,
		},
		{
			ID:              2,
			NodeID:          "node-a",
			CapturedAt:      capturedAt,
			CPUUsagePercent: 12.5,
		},
	}

	views := BuildMetricSnapshotViews(snapshots, 7)
	if len(views) != 2 {
		t.Fatalf("BuildMetricSnapshotViews() len = %d, want 2", len(views))
	}
	if views[0].EdgeConnections != 0 {
		t.Fatalf("older snapshot EdgeConnections = %d, want 0", views[0].EdgeConnections)
	}
	if views[1].EdgeConnections != 7 {
		t.Fatalf("latest snapshot EdgeConnections = %d, want 7", views[1].EdgeConnections)
	}
}

func TestBuildTrafficWindowSummaryFromAccessLogsNilWithoutData(t *testing.T) {
	t.Parallel()

	// Without an access-log store / data, summary is nil.
	if summary := buildTrafficWindowSummaryFromAccessLogs(t.Context(), "missing", time.Now().Add(-time.Hour), time.Now()); summary != nil {
		t.Fatalf("buildTrafficWindowSummaryFromAccessLogs() = %#v, want nil", summary)
	}
}

func TestCapacitySnapshotTrendKeepsIdleSamples(t *testing.T) {
	now := time.Date(2026, 7, 10, 9, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		totals []int64
		used   []int64
		want   float64
	}{
		{"missing totals", []int64{100, 100, 0, 0}, []int64{50, 50, 50, 50}, 50},
		{"idle with known total", []int64{100, 100, 0, 0}, []int64{50, 0, 50, 0}, 25},
		{"no valid denominators", []int64{0, 0, 0, 0}, []int64{50, 0, 50, 0}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var snapshots []*model.OpenFlareMetricSnapshot
			cpu := [...]float64{0, 20, 0, 20}
			for i, total := range tc.totals {
				snapshots = append(snapshots, &model.OpenFlareMetricSnapshot{NodeID: "edge", CapturedAt: now.Add(-time.Duration(i) * time.Second), CPUUsagePercent: cpu[i], MemoryUsedBytes: tc.used[i], MemoryTotalBytes: total})
			}
			points := BuildCapacityTrendPoints(now, snapshots)
			got := points[len(points)-1]
			if got.AverageMemoryUsagePercent != tc.want || got.AverageCPUUsagePercent != 10 || got.ReportedNodes != 1 {
				t.Fatalf("bucket: %+v; want memory %v, CPU 10 and one node", got, tc.want)
			}
		})
	}
}

func TestBuildCapacityTrendPointsFromHourlyFillsBuckets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 10, 9, 30, 0, 0, time.UTC)
	hourly := []*model.OpenFlareMetricHourly{
		{
			Hour:                      now.Add(-3 * time.Hour).Truncate(time.Hour),
			AverageCPUUsagePercent:    42.5,
			AverageMemoryUsagePercent: 61.2,
			ReportedNodes:             1,
		},
		{
			Hour:                      now.Truncate(time.Hour),
			AverageCPUUsagePercent:    12.0,
			AverageMemoryUsagePercent: 50.0,
			ReportedNodes:             2,
		},
	}

	points := BuildCapacityTrendPointsFromHourly(now, hourly)
	if len(points) != observabilityTrendBuckets {
		t.Fatalf("len = %d, want %d", len(points), observabilityTrendBuckets)
	}
	if points[len(points)-4].AverageCPUUsagePercent != 42.5 {
		t.Fatalf("hour-3 cpu = %v, want 42.5", points[len(points)-4].AverageCPUUsagePercent)
	}
	if points[len(points)-1].ReportedNodes != 2 {
		t.Fatalf("current hour reported_nodes = %d, want 2", points[len(points)-1].ReportedNodes)
	}
}

func TestAccessLogTrendsAlignEmptyBuckets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 10, 9, 30, 0, 0, time.UTC)
	traffic, network := buildAccessLogTrends(t.Context(), now, "missing", now.Add(-24*time.Hour))
	if len(traffic) != 24 || len(network) != 24 {
		t.Fatalf("got %d traffic and %d network buckets, want 24 each", len(traffic), len(network))
	}
	for i, point := range network {
		want := now.Truncate(time.Hour).Add(time.Duration(i-23) * time.Hour)
		if !point.BucketStartedAt.Equal(want) || !traffic[i].BucketStartedAt.Equal(want) {
			t.Fatalf("bucket %d network=%v traffic=%v, want %v", i, point.BucketStartedAt, traffic[i].BucketStartedAt, want)
		}
	}
}

func TestBuildHealthSummaryUsesTrafficSummary(t *testing.T) {
	t.Parallel()

	snapshot := &model.OpenFlareMetricSnapshot{
		CPUUsagePercent:  10,
		MemoryUsedBytes:  1,
		MemoryTotalBytes: 10,
	}
	traffic := &TrafficWindowSummary{
		RequestCount: 200,
		ErrorCount:   20, // 10% error rate
	}
	summary := buildHealthSummary(snapshot, traffic, nil)
	if !summary.HasTrafficRisk {
		t.Fatal("HasTrafficRisk = false, want true for 10% error rate with >=100 requests")
	}
	if summary.HasCapacityRisk {
		t.Fatal("HasCapacityRisk = true, want false")
	}
}

func TestBuildDiskIOTrendPointsFromHourlyFillsBuckets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 10, 9, 30, 0, 0, time.UTC)
	hourly := []*model.OpenFlareMetricHourly{
		{
			Hour:           now.Add(-1 * time.Hour).Truncate(time.Hour),
			DiskReadBytes:  1024,
			DiskWriteBytes: 2048,
			ReportedNodes:  1,
		},
	}

	points := BuildDiskIOTrendPointsFromHourly(now, hourly)
	prev := points[len(points)-2]
	if prev.DiskReadBytes != 1024 || prev.DiskWriteBytes != 2048 {
		t.Fatalf("previous hour disk io = %#v, want read=1024 write=2048", prev)
	}
}
