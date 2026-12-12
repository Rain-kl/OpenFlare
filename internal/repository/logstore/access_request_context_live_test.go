//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAccessRequestContextLiveCH(t *testing.T) {
	configureLiveClickHouse(t)
	require.True(t, migrator.MigrateClickHouse().Applied)
	require.False(t, migrator.MigrateClickHouse().Applied)
	ch, err := clickhouse.Open(db.NewClickHouseOptions(false))
	require.NoError(t, err)
	old := db.ChConn
	db.SetChConnForTest(ch)
	t.Cleanup(func() { db.SetChConnForTest(old); require.NoError(t, ch.Close()) })
	store, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	exerciseRequestContext(t, store.AccessLogs)
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		target, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		require.NoError(t, logstore.BeginMigration(ctx))
		original, err := store.AccessLogs.ListForMigration(ctx, 100, 2)
		require.NoError(t, err)
		require.Len(t, original, 2)
		require.NoError(t, target.AccessLogs.EnsurePartitions(ctx, original[0].LoggedAt, original[1].LoggedAt))
		require.NoError(t, target.AccessLogs.ImportNodeAccessLogs(ctx, original))
		exported, err := target.AccessLogs.ListForMigration(ctx, 100, 2)
		require.NoError(t, err)
		require.Equal(t, original, exported)
		// Use distinct raw paging keys in the isolated destination to avoid
		// altering source rows when checking the reverse import.
		offset := uint64(100)
		if dialect == "postgres" {
			offset = 200
		}
		for i := range exported {
			exported[i].ID += offset
		}
		require.NoError(t, store.AccessLogs.ImportNodeAccessLogs(ctx, exported))
		restored, err := store.AccessLogs.ListForMigration(ctx, offset+100, 2)
		require.NoError(t, err)
		require.Equal(t, exported, restored)
		require.NoError(t, logstore.FinishMigration(ctx, ""))
	})
}
