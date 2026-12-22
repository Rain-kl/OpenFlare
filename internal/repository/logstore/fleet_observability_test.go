// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGormFleetObservabilityAggregations(t *testing.T) {
	ctx := context.Background()
	store := newTestGormStoreWithModels(t, &analyticsmodel.NodeAccessLog{}, &analyticsmodel.NodeMetricSnapshot{})
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	require.NoError(t, store.db.Create([]analyticsmodel.NodeAccessLog{
		{ID: 1, NodeID: "edge-a", LoggedAt: base.Add(1 * time.Minute), StatusCode: 200, RequestTimeMs: 20, TCPRTTUs: 10000, OriginTCPRTTUs: 4000},
		{ID: 2, NodeID: "edge-a", LoggedAt: base.Add(2 * time.Minute), StatusCode: 404, RequestTimeMs: 40, TCPRTTUs: 14000, OriginTCPRTTUs: 8000},
		{ID: 3, NodeID: "edge-a", LoggedAt: base.Add(3 * time.Minute), StatusCode: 502, RequestTimeMs: 100, TCPRTTUs: 0, OriginTCPRTTUs: 0},
		{ID: 4, NodeID: "edge-b", LoggedAt: base.Add(10 * time.Minute), StatusCode: 200, RequestTimeMs: 60, TCPRTTUs: 20000, OriginTCPRTTUs: 12000},
		{ID: 5, NodeID: "edge-b", LoggedAt: base.Add(12 * time.Minute), StatusCode: 200, RequestTimeMs: 0, TCPRTTUs: 0, OriginTCPRTTUs: 0},
		{ID: 6, NodeID: "", LoggedAt: base.Add(12 * time.Minute), StatusCode: 500, RequestTimeMs: 999, OriginTCPRTTUs: 999000},
	}).Error)

	require.NoError(t, store.db.Create([]analyticsmodel.NodeMetricSnapshot{
		{ID: 1, NodeID: "edge-a", CapturedAt: base.Add(1 * time.Minute), CPUUsagePercent: 40, MemoryUsedBytes: 2, MemoryTotalBytes: 4, StorageUsedBytes: 30, StorageTotalBytes: 100},
		{ID: 2, NodeID: "edge-a", CapturedAt: base.Add(2 * time.Minute), CPUUsagePercent: 60, MemoryUsedBytes: 0, MemoryTotalBytes: 0, StorageUsedBytes: 50, StorageTotalBytes: 100},
		{ID: 3, NodeID: "edge-b", CapturedAt: base.Add(5 * time.Minute), CPUUsagePercent: 80, MemoryUsedBytes: 3, MemoryTotalBytes: 4, StorageUsedBytes: 90, StorageTotalBytes: 100},
	}).Error)

	query := model.OpenFlareAccessLogQuery{Since: base, Until: base.Add(time.Hour)}
	perfRows, err := store.NodePerformanceBuckets(ctx, query, 3600)
	require.NoError(t, err)
	require.Len(t, perfRows, 2)

	assert.Equal(t, "edge-a", perfRows[0].NodeID)
	assert.Equal(t, base.Unix(), perfRows[0].BucketEpoch)
	assert.Equal(t, int64(3), perfRows[0].RequestCount)
	assert.Equal(t, int64(1), perfRows[0].Status4xxCount)
	assert.Equal(t, int64(1), perfRows[0].Status5xxCount)
	assert.InDelta(t, 160.0, perfRows[0].LatencySumMs, 0.001)
	assert.Equal(t, int64(3), perfRows[0].LatencyCount)
	assert.InDelta(t, 24000.0, perfRows[0].TCPRTTUsSum, 0.001)
	assert.Equal(t, int64(2), perfRows[0].TCPRTTCount)
	assert.InDelta(t, 12000.0, perfRows[0].OriginTCPRTTUsSum, 0.001)
	assert.Equal(t, int64(2), perfRows[0].OriginTCPRTTCount)

	assert.Equal(t, "edge-b", perfRows[1].NodeID)
	assert.Equal(t, int64(2), perfRows[1].RequestCount)
	assert.Equal(t, int64(1), perfRows[1].LatencyCount)
	assert.InDelta(t, 12000.0, perfRows[1].OriginTCPRTTUsSum, 0.001)
	assert.Equal(t, int64(1), perfRows[1].OriginTCPRTTCount)

	quantiles, err := store.LatencyQuantiles(ctx, query, 3600)
	require.NoError(t, err)
	require.NotNil(t, quantiles.Overall)
	// Sorted positive latencies: [20, 40, 60, 100] -> pos = 0.95 * 3 = 2.85 -> 60 + 0.85*(100-60) = 94.0
	assert.InDelta(t, 94.0, *quantiles.Overall, 0.001)
	assert.InDelta(t, 94.0, quantiles.ByBucket[base.Unix()], 0.001)
	// edge-a sorted: [20, 40, 100] -> pos = 0.95 * 2 = 1.9 -> 40 + 0.9*(100-40) = 94.0
	assert.InDelta(t, 94.0, quantiles.ByNode["edge-a"], 0.001)
	assert.InDelta(t, 60.0, quantiles.ByNode["edge-b"], 0.001)

	require.NotNil(t, quantiles.EdgeRTTOverall)
	// Edge RTT (ms): [10, 14, 20] -> pos = 0.95 * 2 = 1.9 -> 14 + 0.9*(20-14) = 19.4
	assert.InDelta(t, 19.4, *quantiles.EdgeRTTOverall, 0.001)
	assert.InDelta(t, 19.4, quantiles.EdgeRTTByBucket[base.Unix()], 0.001)
	assert.InDelta(t, 13.8, quantiles.EdgeRTTByNode["edge-a"], 0.001)
	assert.InDelta(t, 20.0, quantiles.EdgeRTTByNode["edge-b"], 0.001)

	require.NotNil(t, quantiles.OriginRTTOverall)
	// Origin RTT (ms): [4, 8, 12] -> pos = 0.95 * 2 = 1.9 -> 8 + 0.9*(12-8) = 11.6
	assert.InDelta(t, 11.6, *quantiles.OriginRTTOverall, 0.001)
	assert.InDelta(t, 11.6, quantiles.OriginRTTByBucket[base.Unix()], 0.001)
	assert.InDelta(t, 7.8, quantiles.OriginRTTByNode["edge-a"], 0.001)
	assert.InDelta(t, 12.0, quantiles.OriginRTTByNode["edge-b"], 0.001)

	metricRows, err := store.NodeMetricBuckets(ctx, []string{"edge-a", "edge-b"}, base, base.Add(time.Hour), 3600)
	require.NoError(t, err)
	require.Len(t, metricRows, 2)
	assert.Equal(t, int64(2), metricRows[0].SampleCount)
	assert.InDelta(t, 100.0, metricRows[0].CPUSum, 0.001)
	assert.Equal(t, int64(1), metricRows[0].MemoryRatioCount)
	assert.InDelta(t, 50.0, metricRows[0].MemoryRatioSum, 0.001)
	assert.Equal(t, int64(2), metricRows[0].StorageRatioCount)
	assert.InDelta(t, 80.0, metricRows[0].StorageRatioSum, 0.001)

	assert.Equal(t, "edge-b", metricRows[1].NodeID)
	assert.InDelta(t, 75.0, metricRows[1].MemoryRatioSum, 0.001)
}

func TestCHFleetObservabilityQueries(t *testing.T) {
	ctx := context.Background()
	mock := &chMockConn{}
	db.SetChConnForTest(mock)
	t.Cleanup(func() { db.SetChConnForTest(nil) })

	s := newClickHouseStore()
	since := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	until := since.Add(24 * time.Hour)
	q := model.OpenFlareAccessLogQuery{Since: since, Until: until}

	_, err := s.NodePerformanceBuckets(ctx, q, 3600)
	require.NoError(t, err)
	_, err = s.NodeMetricBuckets(ctx, []string{"edge-a"}, since, until, 3600)
	require.NoError(t, err)

	require.Len(t, mock.queries, 2)
	assert.Contains(t, mock.queries[0], "GROUP BY node_id, bucket_epoch")
	assert.Contains(t, mock.queries[0], "request_time_ms > 0")
	assert.Contains(t, mock.queries[0], "origin_tcp_rtt_us > 0")
	assert.Contains(t, mock.queries[1], "node_id IN (?)")
	assert.Contains(t, mock.queries[1], "ram_total > 0")
}
