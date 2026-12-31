//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func openCHWithShortInsertWait(t *testing.T) {
	t.Helper()
	original := testdb.OpenMigratedClickHouse(t)
	// A queued insert would exceed the server's wait limit. Use a fixed
	// queue timeout so this check doesn't depend on client scheduling.
	opts := db.NewClickHouseOptions(true)
	opts.Settings["async_insert_use_adaptive_busy_timeout"] = 0
	opts.Settings["wait_for_async_insert_timeout"] = 1
	conn, err := clickhouse.Open(opts)
	require.NoError(t, err)
	db.SetChConnForTest(conn)
	t.Cleanup(func() { db.SetChConnForTest(original); require.NoError(t, conn.Close()) })
}

func TestTemporalEvidenceLiveCH(t *testing.T) {
	openCHWithShortInsertWait(t)
	st, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	checkEvidence(t, st.AccessLogs)
}

func TestCacheAnalyticsClickHouse(t *testing.T) {
	testdb.OpenMigratedClickHouse(t)
	s, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	exerciseCacheAnalytics(t, s.AccessLogs)
}
