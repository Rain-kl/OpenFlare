//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	chdriver "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The pending page has only one row, so the cap is crossed by the full fold,
// not by signature discovery. The earlier verified fact must remain visible.
func exerciseLimitedCapacityFold(t *testing.T, s logstore.ObservabilityStore) {
	t.Helper()
	ctx := t.Context()
	h := time.Now().UTC().Truncate(time.Hour).Add(-6 * time.Hour)
	key := m.CapacityHourKey{NodeID: "limited-capacity", Hour: h.Unix()}
	rows := make([]m.NodeMetricSnapshot, 100)
	for i := range rows {
		rows[i] = m.NodeMetricSnapshot{ID: uint64(1800000 + i), NodeID: key.NodeID, CapturedAt: h.Add(time.Duration(i) * time.Second)}
	}
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, rows))
	n, e := s.DrainFrozenCapacityPage(ctx, key, 72)
	require.NoError(t, e)
	require.Equal(t, len(rows), n)
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{{ID: 1800101, NodeID: key.NodeID, CapturedAt: h.Add(120 * time.Second)}}))
	limited := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"max_result_rows": 8, "result_overflow_mode": "break", "max_block_size": 1, "max_threads": 1,
	}))
	_, e = s.DrainFrozenCapacityPage(limited, key, 73)
	require.Error(t, e, "a partial fold must not publish or acknowledge")
	prior := key
	prior.Hour--
	old, e := s.ListCapacityFacts(ctx, key.Hour, &prior, 1)
	require.NoError(t, e)
	require.Len(t, old, 1)
	require.EqualValues(t, len(rows), old[0].CPUUsageCount)
	require.EqualValues(t, 72, old[0].Revision)
	n, e = s.DrainFrozenCapacityPage(ctx, key, 74)
	require.NoError(t, e)
	require.Equal(t, 1, n)
	newRows, e := s.ListCapacityFacts(ctx, key.Hour, &prior, 1)
	require.NoError(t, e)
	require.Len(t, newRows, 1)
	require.EqualValues(t, len(rows)+1, newRows[0].CPUUsageCount)
}

// The fixture creates its own database on an explicitly supplied test server.
// Never use the application's configured database for destructive test cleanup.
func configureLiveClickHouse(t *testing.T) {
	t.Helper()
	addr := os.Getenv("OPENFLARE_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("no dedicated ClickHouse test server")
	}
	ctx := context.Background()
	conn, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: "default"}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	name := fmt.Sprintf("test_logstore_%d", time.Now().UnixNano())
	require.NoError(t, conn.Exec(ctx, "CREATE DATABASE "+name))
	t.Cleanup(func() { require.NoError(t, conn.Exec(ctx, "DROP DATABASE "+name+" SYNC")) })
	prev := config.Config.ClickHouse
	config.Config.ClickHouse.Enabled = true
	config.Config.ClickHouse.Hosts = []string{addr}
	config.Config.ClickHouse.Database = name
	config.Config.ClickHouse.Username = "default"
	config.Config.ClickHouse.Password = ""
	config.Config.ClickHouse.DialTimeout = 5
	t.Cleanup(func() { config.Config.ClickHouse = prev })
}

func TestCapacityFactsLiveCH(t *testing.T) {
	configureLiveClickHouse(t)
	ctx := t.Context()
	// Exercise the real last pre-parity schema, including history with no source raw rows.
	prior := clickhouse.OpenDB(db.NewClickHouseOptions(false))
	t.Cleanup(func() { require.NoError(t, prior.Close()) })
	g, err := goose.NewProvider(goose.DialectClickHouse, prior, os.DirFS("../../infra/persistence/migrator/goose/clickhouse"), goose.WithTableName("goose_clickhouse_version"), goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = g.UpTo(ctx, 202612050001)
	require.NoError(t, err)
	base := time.Now().UTC().Truncate(time.Hour).Add(-36 * time.Hour)
	_, err = prior.ExecContext(ctx, "INSERT INTO of_node_metric_snapshots (id,node_id,captured_at,created_at,cpu,ram,ram_total,net_total_down) SELECT number+1,'legacy',addSeconds(?,toInt64(number)),?,0,50,if(number<2,100,0),[100,110,5,25][number+1] FROM numbers(4)", base, base)
	require.NoError(t, err)
	_, err = prior.ExecContext(ctx, "INSERT INTO of_node_metric_capacity_hourly VALUES ('history-only',?,40,4,0,0,5,110,0,0,0,0,0,0)", base)
	require.NoError(t, err)
	for _, dialect := range []string{"sqlite", "postgres"} {
		_, err = prior.ExecContext(ctx, "INSERT INTO of_node_metric_capacity_hourly VALUES (?, ?,40,4,0,0,5,110,0,0,0,0,0,0)", "sealed-"+dialect, base)
		require.NoError(t, err)
	}
	require.True(t, migrator.MigrateClickHouse().Applied)
	require.False(t, migrator.MigrateClickHouse().Applied)
	ch, err := clickhouse.Open(db.NewClickHouseOptions(false))
	require.NoError(t, err)
	oldConn := db.ChConn
	db.SetChConnForTest(ch)
	t.Cleanup(func() { db.SetChConnForTest(oldConn); require.NoError(t, ch.Close()) })
	store, err := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, err)
	key := m.CapacityHourKey{NodeID: "legacy", Hour: base.Unix() - 1}
	hours, err := store.Observability.ListLegacyCapacityFacts(ctx, base.Unix(), &key, 1)
	require.NoError(t, err)
	require.Len(t, hours, 1)
	require.EqualValues(t, 105, hours[0].NetworkRxBytes)
	require.EqualValues(t, 2, hours[0].MemoryUsageCount)
	// Before and after a late sample, historical covered samples must never be charged twice.
	old, err := store.Observability.ReadCapacityHourInputs(ctx, "legacy", base)
	require.NoError(t, err)
	require.EqualValues(t, 4, old.CPUUsageCount)
	late := m.NodeMetricSnapshot{ID: 199999, NodeID: "legacy", CapturedAt: base.Add(10 * time.Minute), NetworkRxBytes: 150, MemoryTotalBytes: 0}
	require.NoError(t, store.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{late}))
	require.NoError(t, store.Observability.PublishFrozenCapacityHours(ctx, []m.CapacityHourKey{{NodeID: "legacy", Hour: base.Unix()}}, 20))
	current, err := store.Observability.ListCapacityFacts(ctx, base.Unix(), &key, 1)
	require.NoError(t, err)
	require.Len(t, current, 1)
	require.EqualValues(t, 145, current[0].NetworkRxBytes)
	require.EqualValues(t, 5, current[0].CPUUsageCount)
	require.EqualValues(t, 2, current[0].MemoryUsageCount)
	historical, err := store.Observability.ListMetricHourly(ctx, "history-only", base)
	require.NoError(t, err)
	require.Len(t, historical, 1)
	require.EqualValues(t, 105, historical[0].NetworkRxBytes)
	var n uint64
	require.NoError(t, ch.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database=currentDatabase() AND name='of_node_metric_capacity_hourly_mv'").Scan(&n))
	require.Zero(t, n)

	t.Run("frozen_bidirectional", func(t *testing.T) { exerciseCapacityCutover(t, store, base) })
	exerciseNaturalCapacityIdentity(t, store.Observability)
	exerciseHotCapacityHour(t, store.Observability)
	t.Run("partial_fold_cannot_acknowledge", func(t *testing.T) { exerciseLimitedCapacityFold(t, store.Observability) })
	exerciseCapacityFacts(t, store.Observability)
	t.Run("active_capacity_fence", func(t *testing.T) {
		testdb.OpenMigratedSQLite(t)
		exerciseActiveCapacity(t, store.Observability, "clickhouse")
	})
	t.Run("old_server_write_finishes_last", func(t *testing.T) { exerciseLateNativeCapacityRevision(t, ch, store.Observability) })
	exerciseFrozenMetricWindow(t, store.Observability)
	exerciseCapacityRetention(t, store.Observability)
	exercisePendingCapacity(t, store.Observability, func() { require.NoError(t, ch.Exec(ctx, "OPTIMIZE TABLE of_node_capacity_samples FINAL")) })
	exerciseHistoricalRawBackfill(t, store.Observability, func() {
		require.NoError(t, ch.Exec(ctx, "ALTER TABLE of_node_capacity_samples DELETE WHERE node_id=? SETTINGS mutations_sync=1", "r2b-upgrade"))
	})

}

// A real earlier INSERT remains active inside the ClickHouse server while a
// different ticket commits a newer fact. Losing the first acknowledgement
// must never let that eventual server write win, even before compaction.
func exerciseLateNativeCapacityRevision(t *testing.T, ch chdriver.Conn, s logstore.ObservabilityStore) {
	t.Helper()
	testdb.OpenMigratedSQLite(t)
	ctx := context.Background()
	base, e := logstore.ReserveCapacityRevision(ctx, 0)
	require.NoError(t, e)
	old, e := logstore.ReserveCapacityRevision(ctx, 0)
	require.NoError(t, e)
	newer, e := logstore.ReserveCapacityRevision(ctx, 0)
	require.NoError(t, e)
	require.Greater(t, newer, old)
	const node = "r2b-late-ticket"
	h := time.Now().UTC().Truncate(time.Hour).Add(-3 * time.Hour).Unix()
	touched := []m.CapacityHourKey{{NodeID: node, Hour: h}}
	rows := []m.NodeMetricSnapshot{{ID: 99761, NodeID: node, CapturedAt: time.Unix(h, 0).UTC()}, {ID: 99762, NodeID: node, CapturedAt: time.Unix(h+1, 0).UTC(), NetworkRxBytes: 55}}
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, rows))
	require.NoError(t, s.PublishFrozenCapacityHours(ctx, touched, base))
	id := fmt.Sprintf("synthetic-capacity-fence-%d", time.Now().UnixNano())
	q := "INSERT INTO of_node_capacity_hours (" + m.CapacityHour{}.InsertColumns() + ") SELECT ?, ?, 'adjacent-v1', ?, 0, 1, 0, 0, 3, 0, 0, 0, NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL FROM numbers(1) WHERE sleep(1.6)=0"
	done := make(chan error, 1)
	go func() { done <- ch.Exec(clickhouse.Context(ctx, clickhouse.WithQueryID(id)), q, node, h, old) }()
	known := false
	require.Eventually(t, func() bool {
		var n uint64
		if e := ch.QueryRow(ctx, "SELECT count() FROM system.processes WHERE query_id=?", id).Scan(&n); e == nil && n > 0 {
			known = true
		}
		return known
	}, 2*time.Second, 10*time.Millisecond)
	current := m.CapacityHour{NodeID: node, Hour: h, SourceAlgorithm: m.CapacityAdjacent, Revision: newer, CPUUsageCount: 2, NetworkRxBytes: 55}
	// 即使已存的较老版本恰好也是55，也必须推进围栏，挡住仍在 ClickHouse 内执行的中间版本。
	require.NoError(t, s.PublishFrozenCapacityHours(ctx, touched, newer))
	select {
	case e := <-done:
		t.Fatalf("old server write already finished before the new write (%v)", e)
	default:
	}
	require.NoError(t, <-done)
	check := func() {
		key := m.CapacityHourKey{NodeID: node, Hour: h - 1}
		rows, e := s.ListCapacityFacts(ctx, h, &key, 1)
		require.NoError(t, e)
		require.Equal(t, []m.CapacityHour{current}, rows)
	}
	check()
	require.NoError(t, ch.Exec(ctx, "OPTIMIZE TABLE of_node_capacity_hours FINAL"))
	check()
}

// A real capture, replay, verify and reverse switch. A destination-only node
// survives. Modifying an already witnessed bucket is rejected before mutation.
func exerciseCapacityCutover(t *testing.T, ch *logstore.Store, base time.Time) {
	t.Run("shared_legacy_ancestry", func(t *testing.T) { exerciseLegacyCapacityAncestry(t, ch, base) })
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		now := base.Add(time.Hour)
		rel, e := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, e)
		local := m.CapacityHour{NodeID: "target-only-" + dialect, Hour: base.Unix(), SourceAlgorithm: m.CapacityAdjacent, Revision: 9, CPUUsageCount: 1}
		require.NoError(t, rel.Observability.PutCapacityFacts(ctx, []m.CapacityHour{local}))
		lineage := "ancestral-" + dialect
		identity := uint64(640000)
		if dialect == "postgres" {
			identity += 100
		}
		hourKey := m.CapacityHourKey{NodeID: lineage, Hour: base.Unix()}
		initial := m.NodeMetricSnapshot{NodeID: lineage, ID: identity, CapturedAt: base.Add(15 * time.Minute), NetworkRxBytes: 55}
		require.NoError(t, ch.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{initial}))
		n, e := ch.Observability.DrainFrozenCapacityPage(ctx, hourKey, 54)
		require.NoError(t, e)
		require.Equal(t, 1, n)
		plan, e := logstore.PrepareFrozenCapacityTransfer(ctx, ch, rel, now)
		require.NoError(t, e)
		t.Cleanup(func() { require.NoError(t, plan.Close()) })
		// Same source payload as the Goose fixture, projected with rev=0 on replay.
		require.NoError(t, rel.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{{ID: 1, NodeID: "legacy", CapturedAt: base, MemoryTotalBytes: 100, MemoryUsedBytes: 50, NetworkRxBytes: 100}}))
		require.NoError(t, plan.ApplyAndVerify(ctx))
		require.NoError(t, plan.ApplyAndVerify(ctx))
		require.NoError(t, plan.Close())
		f, e := rel.Observability.ReadCapacityHourInputs(ctx, "legacy", base)
		require.NoError(t, e)
		require.EqualValues(t, 5, f.CPUUsageCount)
		require.EqualValues(t, 145, f.NetworkRxBytes)
		key := m.CapacityHourKey{NodeID: "history-only", Hour: base.Unix() - 1}
		orig, e := rel.Observability.ListLegacyCapacityFacts(ctx, base.Unix(), &key, 1)
		require.NoError(t, e)
		require.EqualValues(t, 105, orig[0].NetworkRxBytes)
		// A new observation on the switched active store changes the SAME hour.
		next := initial
		next.CapturedAt = next.CapturedAt.Add(10 * time.Second)
		next.ID++
		next.NetworkRxBytes = 66
		require.NoError(t, rel.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{next}))
		n, e = rel.Observability.DrainFrozenCapacityPage(ctx, hourKey, 60)
		require.NoError(t, e)
		require.Equal(t, 1, n)
		firstTry, e := logstore.PrepareFrozenCapacityTransfer(ctx, rel, ch, now)
		require.NoError(t, e)
		require.NoError(t, firstTry.Close())
		// Interruption after raw replay but before publishing target facts: raw
		// now matches on both stores, but the target's pending row has no ACK.
		require.NoError(t, ch.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{next}))
		back, e := logstore.PrepareFrozenCapacityTransfer(ctx, rel, ch, now)
		require.NoError(t, e)
		t.Cleanup(func() { require.NoError(t, back.Close()) })
		require.NoError(t, back.ApplyAndVerify(ctx))
		require.NoError(t, back.Close())
		delivered, e := ch.Observability.ListMetricHourly(ctx, lineage, base)
		require.NoError(t, e)
		require.Len(t, delivered, 1)
		require.EqualValues(t, 11, delivered[0].NetworkRxBytes)
		want, e := ch.Observability.ListMetricHourly(ctx, local.NodeID, base)
		require.NoError(t, e)
		require.Len(t, want, 1)
		local.Revision++
		local.CPUUsageCount++
		require.NoError(t, rel.Observability.PutCapacityFacts(ctx, []m.CapacityHour{local}))
		denied, e := logstore.PrepareFrozenCapacityTransfer(ctx, rel, ch, now)
		require.ErrorContains(t, e, "conflicting")
		require.Nil(t, denied)
		kept, e := ch.Observability.ListCapacityFacts(ctx, base.Unix(), &m.CapacityHourKey{NodeID: local.NodeID, Hour: base.Unix() - 1}, 1)
		require.NoError(t, e)
		require.EqualValues(t, 1, kept[0].CPUUsageCount)
		// Two branches added different immutable observations for the same node.
		// A conflict in one node must not update anything on the destination.
		// Restore the unrelated synthetic fact first so the fork is the cause.
		require.NoError(t, ch.Observability.PutCapacityFacts(ctx, []m.CapacityHour{local}))
		left, right := next, next
		left.ID += 10
		left.CapturedAt = left.CapturedAt.Add(time.Minute)
		left.NetworkRxBytes += 3
		right.ID += 11
		right.CapturedAt = right.CapturedAt.Add(2 * time.Minute)
		right.NetworkRxBytes += 4
		require.NoError(t, rel.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{left}))
		require.NoError(t, ch.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{right}))
		refused, e := logstore.PrepareFrozenCapacityTransfer(ctx, rel, ch, now)
		require.ErrorContains(t, e, "divergent")
		require.Nil(t, refused)
		unchanged, e := ch.Observability.ListMetricHourly(ctx, lineage, base)
		require.NoError(t, e)
		require.Equal(t, delivered, unchanged)

	})
}
