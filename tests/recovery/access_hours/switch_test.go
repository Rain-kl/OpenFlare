// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package access_hours_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tasks"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLogSwitchPreservesBothHourlyReports(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		prepareCHUpgrade(t, nil)
		ctx := t.Context()
		prev := config.Config.ClickHouse.Enabled
		config.Config.ClickHouse.Enabled = true
		t.Cleanup(func() { config.Config.ClickHouse.Enabled = prev })
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		src, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		hour := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
		require.NoError(t, src.AccessLogs.EnsurePartitions(ctx, hour, hour.AddDate(0, 1, 0)))
		require.NoError(t, src.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{
			{ID: 1, NodeID: "edge", LoggedAt: hour, BytesSent: 99},
			{ID: 2, NodeID: "edge", LoggedAt: hour.Add(time.Minute), StatusCode: 503, BytesSent: 1},
		}))
		_, err = src.AccessLogs.DeleteBefore(ctx, hour.Add(time.Second))
		require.NoError(t, err)
		require.NoError(t, src.UserAccessLogs.BatchInsert(ctx, []m.UserAccessLog{{ID: 3, CreatedAt: hour.Add(123456 * time.Microsecond)}}))
		require.NoError(t, src.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{
			{ID: 4, NodeID: "edge", CapturedAt: hour, CPUUsagePercent: 20, MemoryUsedBytes: 50, MemoryTotalBytes: 100},
			{ID: 5, NodeID: "edge", CapturedAt: hour.Add(time.Second)},
		}))
		n, err := src.Observability.DrainFrozenCapacityPage(ctx, m.CapacityHourKey{NodeID: "edge", Hour: hour.Unix()}, 2)
		require.NoError(t, err)
		require.Equal(t, 2, n)
		for _, target := range []string{"clickhouse", dialect} {
			_, err := (&tasks.LogDBSwitchHandler{}).Execute(ctx, []byte(fmt.Sprintf(`{"target":%q}`, target)))
			require.NoError(t, err)
			dst, err := logstore.BuildForMigration(ctx, target)
			require.NoError(t, err)
			access, err := dst.Observability.ListAccessLogHourly(ctx, "edge", hour)
			require.NoError(t, err)
			require.Len(t, access, 1)
			require.EqualValues(t, 2, access[0].RequestCount)
			require.EqualValues(t, 100, access[0].BytesSent)
			metrics, err := dst.Observability.ListMetricHourly(ctx, "edge", hour)
			require.NoError(t, err)
			require.Len(t, metrics, 1)
			require.Equal(t, 10.0, metrics[0].AverageCPUUsagePercent)
			require.Equal(t, 50.0, metrics[0].AverageMemoryUsagePercent)
			audit, err := dst.UserAccessLogs.ListForMigration(ctx, 0, 10)
			require.NoError(t, err)
			require.Len(t, audit, 1)
			require.True(t, audit[0].CreatedAt.Equal(hour.Add(123456*time.Microsecond)))
		}
	})
}

func TestDuplicateObservationStopsExport(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	prepareCHUpgrade(t, nil)
	ctx := t.Context()
	src, err := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, err)
	require.NoError(t, db.ChConn.Exec(ctx, "INSERT INTO of_node_ping_records(id,recorded_at) VALUES (7,now()),(7,now())"))
	require.ErrorContains(t, src.Observability.CheckObservabilityExport(ctx), "of_node_ping_records: log IDs must be unique")
}
