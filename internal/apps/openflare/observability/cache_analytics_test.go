// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"testing"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestGetCacheAnalyticsClampsWindowAndReturnsReport(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	now := time.Now().UTC().Add(-10 * time.Minute)
	st, err := logstore.Active(t.Context())
	require.NoError(t, err)
	require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(t.Context(), []analyticsmodel.NodeAccessLog{
		{ID: 101, NodeID: "edge-1", LoggedAt: now, Host: "static.example.com", Path: "/a.js", CacheStatus: "HIT", StatusCode: 200, BytesSent: 120},
		{ID: 102, NodeID: "edge-1", LoggedAt: now, Host: "static.example.com", Path: "/b.js", CacheStatus: "-", CacheReason: "shared_cache_not_declared", OriginFetched: true, StatusCode: 200, BytesSent: 80},
		{ID: 103, NodeID: "edge-1", LoggedAt: now, Host: "static.example.com.cn", Path: "/other.js", CacheStatus: "HIT", StatusCode: 200, BytesSent: 500},
	}))

	res, err := GetCacheAnalytics(t.Context(), CacheAnalyticsQuery{Host: "STATIC.EXAMPLE.COM", Hours: 999, Limit: 999})
	require.NoError(t, err)
	require.Equal(t, maxCacheAnalyticsHours, res.Hours)
	require.EqualValues(t, 2, res.Summary.TotalRequests)
	require.EqualValues(t, 1, res.Summary.HitRequests)
	require.EqualValues(t, 1, res.Summary.UncachedEligibleRequests)
	require.EqualValues(t, 2, res.Summary.EligibleRequests)
	require.InDelta(t, 50.0, res.Summary.EligibleHitRate, 0.01)
	require.Len(t, res.UncachedReasons, 1)
	require.Equal(t, "shared_cache_not_declared", res.UncachedReasons[0].Reason)
	require.Empty(t, res.RepeatedOriginAssets)
}
