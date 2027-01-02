// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCacheAnalytics(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		s, err := logstore.BuildForMigration(t.Context(), dialect)
		require.NoError(t, err)
		exerciseCacheAnalytics(t, s.AccessLogs)
	})
}

func exerciseCacheAnalytics(t *testing.T, st logstore.AccessLogStore) {
	t.Helper()
	ctx := t.Context()
	until := time.Now().UTC().Truncate(time.Second)
	since := until.Add(-time.Hour)
	require.NoError(t, st.EnsurePartitions(ctx, since, until))

	rows := []analyticsmodel.NodeAccessLog{
		{ID: 1, NodeID: "edge-1", LoggedAt: since.Add(time.Minute), Host: "cdn.example.com", Path: "/assets/app.js", CacheStatus: "HIT", StatusCode: 200, BytesSent: 300},
		{ID: 2, NodeID: "edge-1", LoggedAt: since.Add(2 * time.Minute), Host: "cdn.example.com", Path: "/assets/style.css", CacheStatus: "HIT_MESH", StatusCode: 200, BytesSent: 200},
		{ID: 3, NodeID: "edge-1", LoggedAt: since.Add(3 * time.Minute), Host: "cdn.example.com", Path: "/assets/cold.js", CacheStatus: "MISS", OriginFetched: true, OriginBytes: 125, StatusCode: 200, BytesSent: 150},
		{ID: 4, NodeID: "edge-1", LoggedAt: since.Add(4 * time.Minute), Host: "cdn.example.com", Path: "/assets/miss.js", CacheStatus: "-", CacheReason: "shared_cache_not_declared", OriginFetched: true, OriginBytes: 172, StatusCode: 200, BytesSent: 250},
		{ID: 5, NodeID: "edge-1", LoggedAt: since.Add(5 * time.Minute), Host: "cdn.example.com", Path: "/assets/miss.js", CacheStatus: "EXPIRED", OriginFetched: true, OriginBytes: 100, StatusCode: 200, BytesSent: 200},
		{ID: 6, NodeID: "edge-1", LoggedAt: since.Add(6 * time.Minute), Host: "cdn.example.com", Path: "/private/me", CacheStatus: "BYPASS", CacheReason: "cache_excluded", StatusCode: 200, BytesSent: 100},
		{ID: 7, NodeID: "edge-1", LoggedAt: since.Add(7 * time.Minute), Host: "cdn.example.com", Path: "/api/user", CacheStatus: "-", CacheReason: "path_mismatch", StatusCode: 200, BytesSent: 100},
		{ID: 8, NodeID: "edge-2", LoggedAt: since.Add(8 * time.Minute), Host: "cdn.example.com.net", Path: "/assets/app.js", CacheStatus: "HIT", StatusCode: 200, BytesSent: 900},
		{ID: 9, NodeID: "edge-1", LoggedAt: since.Add(9 * time.Minute), Host: "cdn.example.com", Path: "/assets/app.js", CacheStatus: "REVALIDATED", OriginFetched: true, BytesSent: 300},
		{ID: 10, NodeID: "edge-1", LoggedAt: since.Add(10 * time.Minute), Host: "cdn.example.com", Path: "/assets/miss.js", CacheStatus: "-", CacheReason: "private", OriginFetched: true, OriginBytes: 9, BytesSent: 100},
		{ID: 11, NodeID: "edge-1", LoggedAt: since.Add(11 * time.Minute), Host: "cdn.example.com", Path: "/assets/miss.js", CacheStatus: "-", CacheReason: "cache_lock"},
		{ID: 12, NodeID: "edge-1", LoggedAt: since.Add(12 * time.Minute), Host: "cdn.example.com", Path: "/pages", CacheStatus: "PAGES_HIT", BytesSent: 400},
		// Ordinary misses carry no cache_reason; the latest recorded reason must still be reported.
		{ID: 13, NodeID: "edge-1", LoggedAt: since.Add(13 * time.Minute), Host: "cdn.example.com", Path: "/assets/miss.js", CacheStatus: "MISS", OriginFetched: true, OriginBytes: 50, StatusCode: 200, BytesSent: 60},
	}
	require.NoError(t, st.BatchInsertNodeAccessLogs(ctx, rows))

	report, err := st.CacheAnalytics(ctx, model.OpenFlareAccessLogQuery{
		ExactHost: "cdn.example.com",
		Since:     since,
		Until:     until,
	}, 10)
	require.NoError(t, err)
	require.EqualValues(t, 11, report.Summary.TotalRequests)
	require.EqualValues(t, 7, report.Summary.EligibleRequests)
	require.EqualValues(t, 2, report.Summary.HitRequests)
	require.EqualValues(t, 1, report.Summary.LocalHitRequests)
	require.EqualValues(t, 1, report.Summary.MeshHitRequests)
	require.EqualValues(t, 6, report.Summary.OriginRequests)
	require.EqualValues(t, 4, report.Summary.MissRequests)
	require.EqualValues(t, 1, report.Summary.UncachedEligibleRequests)
	require.EqualValues(t, 1, report.Summary.BypassRequests)
	require.EqualValues(t, 1760, report.Summary.TotalBytes)
	require.EqualValues(t, 800, report.Summary.HitBytes)
	require.InDelta(t, 18.18, report.Summary.OverallHitRate, 0.01)
	require.InDelta(t, 28.57, report.Summary.EligibleHitRate, 0.01)
	require.InDelta(t, 45.45, report.Summary.BandwidthHitRate, 0.01)
	require.InDelta(t, 50.0, report.Summary.LocalHitShare, 0.01)
	require.InDelta(t, 50.0, report.Summary.MeshHitShare, 0.01)

	require.Equal(t, []analyticsmodel.CacheReasonCount{
		{Reason: "cache_excluded", Count: 1},
		{Reason: "cache_lock", Count: 1},
		{Reason: "path_mismatch", Count: 1},
		{Reason: "private", Count: 1},
		{Reason: "shared_cache_not_declared", Count: 1},
	}, report.UncachedReasons)
	require.Equal(t, []analyticsmodel.CacheOriginResourceRank{
		{Host: "cdn.example.com", Path: "/assets/miss.js", MissCount: 4, OriginBytes: 331, LastReason: "private"},
	}, report.RepeatedOriginAssets)
}
