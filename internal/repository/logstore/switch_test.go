// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUserAccessTrendUsesUTCDateAcrossDatabases(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, database string, gdb *gorm.DB) {
		ctx := t.Context()
		if database == "postgres" {
			require.NoError(t, gdb.Exec("SET TIME ZONE 'Asia/Shanghai'").Error)
		}
		store, err := logstore.BuildForMigration(ctx, database)
		require.NoError(t, err)
		start := time.Date(2026, time.December, 10, 0, 0, 0, 0, time.UTC)
		require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, start, start.AddDate(0, 0, 2)))
		shanghai := time.FixedZone("UTC+8", 8*3600)
		newYork := time.FixedZone("UTC-5", -5*3600)
		require.NoError(t, store.UserAccessLogs.BatchInsert(ctx, []analyticsmodel.UserAccessLog{
			{ID: 1, CreatedAt: time.Date(2026, time.December, 11, 7, 30, 0, 0, shanghai)},
			{ID: 2, CreatedAt: time.Date(2026, time.December, 11, 8, 30, 0, 0, shanghai)},
			{ID: 3, CreatedAt: time.Date(2026, time.December, 9, 19, 30, 0, 0, newYork)},
		}))
		trend, err := store.UserAccessLogs.GetDailyTrend(ctx, start.In(newYork), 3)
		require.NoError(t, err)
		require.Equal(t, []analyticsmodel.DailyTrend{
			{Date: "2026-12-10", Count: 2},
			{Date: "2026-12-11", Count: 1},
			{Date: "2026-12-12", Count: 0},
		}, trend)
	})
}

func TestLogDatabaseFreezeFencesFlushAndSwitchesDestination(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, source string, _ *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, source))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))

		started, release := make(chan struct{}), make(chan struct{})
		finished := make(chan error, 1)
		go func() {
			finished <- logstore.WriteActive(ctx, func(_ context.Context, _ *logstore.Store) error {
				close(started)
				<-release
				return nil
			})
		}()
		select {
		case <-started:
		case err := <-finished:
			t.Fatalf("failed to start batch: %v", err)
		}

		blockedCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		err := logstore.BeginMigration(blockedCtx)
		cancel()
		close(release)
		require.NoError(t, <-finished)
		require.Error(t, err, "migration cannot freeze while another process holds the write barrier")

		require.NoError(t, logstore.BeginMigration(ctx))
		require.ErrorIs(t, logstore.BeginMigration(ctx), logstore.ErrMigrating)
		require.ErrorIs(t, logstore.WriteActive(ctx, func(context.Context, *logstore.Store) error {
			t.Fatal("batch started while database is frozen")
			return nil
		}), logstore.ErrMigrating)
		require.NoError(t, logstore.FinishMigration(ctx, "clickhouse"))

		require.NoError(t, logstore.WriteActive(ctx, func(ctx context.Context, store *logstore.Store) error {
			destination, err := store.Status.ActiveDatabase(ctx)
			require.NoError(t, err)
			require.Equal(t, "clickhouse", destination)
			return nil
		}))
	})
}
