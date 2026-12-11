// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCHListLatestMetricSnapshots_UsesLimit1ByNodeID(t *testing.T) {
	ctx := context.Background()
	mock := &chMockConn{}
	db.SetChConnForTest(mock)
	t.Cleanup(func() { db.SetChConnForTest(nil) })

	s := newClickHouseStore()
	since := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	_, err := s.ListLatestMetricSnapshots(ctx, "", since)
	require.NoError(t, err)
	require.Len(t, mock.queries, 1)
	assert.Contains(t, mock.queries[0], "LIMIT 1 BY node_id")
	assert.Contains(t, mock.queries[0], analyticsmodel.NodeMetricSnapshot{}.TableName())
	assert.Contains(t, mock.queries[0], "captured_at DESC")
	assert.NotContains(t, mock.queries[0], "LIMIT ?")
	require.Len(t, mock.queryArgs, 1)
	require.Len(t, mock.queryArgs[0], 1)
	assert.Equal(t, since, mock.queryArgs[0][0])
}

func TestCHNodePageSamplingIsScopedPerNodeAndTask(t *testing.T) {
	mock := &chMockConn{}
	db.SetChConnForTest(mock)
	t.Cleanup(func() { db.SetChConnForTest(nil) })
	ctx := context.Background()
	store := newClickHouseStore()
	since := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	_, err := store.ListLatestMetricSnapshotsByNodeIDs(ctx, []string{"edge-a", "edge-b"}, since)
	require.NoError(t, err)
	_, err = store.ListRecentPingRecordsByTask(ctx, map[uint]analyticsmodel.PingTaskWindow{
		1: {NodeIDs: []string{"edge-a", "edge-b"}, Since: since},
		2: {NodeIDs: []string{"edge-b"}, Since: since.Add(-time.Hour)},
	}, 12)
	require.NoError(t, err)

	require.Len(t, mock.queries, 2)
	assert.Contains(t, mock.queries[0], "node_id IN (?, ?) AND captured_at >= ?")
	assert.Contains(t, mock.queries[0], "LIMIT 1 BY node_id")
	assert.Equal(t, []any{"edge-a", "edge-b", since}, mock.queryArgs[0])
	assert.Contains(t, mock.queries[1], "(task_id = ? AND recorded_at >= ? AND node_id IN (?, ?)) OR (task_id = ? AND recorded_at >= ? AND node_id IN (?))")
	assert.Contains(t, mock.queries[1], "LIMIT ? BY node_id, task_id")
	assert.Equal(t, []any{uint64(1), since, "edge-a", "edge-b", uint64(2), since.Add(-time.Hour), "edge-b", 12}, mock.queryArgs[1])
}

func TestHourlyRollupCoversWindow(t *testing.T) {
	since := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	assert.True(t, hourlyRollupCoversWindow(since, since))
	assert.True(t, hourlyRollupCoversWindow(since.Add(2*time.Hour), since))
	assert.False(t, hourlyRollupCoversWindow(since.Add(3*time.Hour), since))
	assert.True(t, hourlyRollupCoversWindow(time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC), time.Time{}))
}
