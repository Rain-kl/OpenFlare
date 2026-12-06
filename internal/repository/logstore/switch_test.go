// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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
