// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package access_hours_test

import (
	"context"
	"fmt"
	"net/netip"
	"os"

	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
)

func prepareCHUpgrade(t *testing.T, pre func()) {
	prepareCHExpect(t, pre, true)
}
func prepareCHExpect(t *testing.T, pre func(), wantSuccess bool) {
	t.Helper()
	addr := os.Getenv("OPENFLARE_TEST_CH_LOOPBACK")
	if addr == "" {
		t.Skip("set a disposable loopback native ClickHouse address")
	}
	a, e := netip.ParseAddrPort(addr)
	require.NoError(t, e)
	require.True(t, a.Addr().IsLoopback())
	opts := clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Username: "default", Password: os.Getenv("OPENFLARE_TEST_CH_PASSWORD")}}
	admin, e := clickhouse.Open(&opts)
	require.NoError(t, e)
	t.Cleanup(func() { _ = admin.Close() })
	schema := fmt.Sprintf("access_hours_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec(t.Context(), "CREATE DATABASE "+schema))
	t.Cleanup(func() { _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+schema) })
	opts.Auth.Database = schema
	sqlDB := clickhouse.OpenDB(&opts)
	t.Cleanup(func() { _ = sqlDB.Close() })
	prov, e := goose.NewProvider("clickhouse", sqlDB, os.DirFS("../../../internal/infra/persistence/migrator/goose/clickhouse"), goose.WithTableName("goose_clickhouse_version"), goose.WithDisableGlobalRegistry(true))
	require.NoError(t, e)
	conn, e := clickhouse.Open(&opts)
	require.NoError(t, e)
	old := db.ChConn
	db.SetChConnForTest(conn)
	t.Cleanup(func() { db.SetChConnForTest(old); _ = conn.Close() })
	if pre != nil {
		_, e = prov.UpTo(t.Context(), 202612050001)
		require.NoError(t, e)
		pre()
	}
	_, e = prov.Up(t.Context())
	if wantSuccess {
		require.NoError(t, e)
	} else {
		require.Error(t, e)
	}
}

func TestAccessHourSwitch(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			var primary = testdb.OpenMigratedSQLite
			if engine == "postgres" {
				primary = testdb.OpenMigratedPostgres
			}
			g := primary(t)
			ctx := t.Context()
			require.NoError(t, g.Where("key=?", model.ConfigKeyLogDatabase).Assign(model.SystemConfig{Value: "clickhouse"}).FirstOrCreate(&model.SystemConfig{Key: model.ConfigKeyLogDatabase}).Error)
			at := time.Now().UTC().Truncate(time.Hour)
			prepareCHUpgrade(t, func() {
				require.NoError(t, db.ChConn.Exec(ctx, "INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES (?,?,?,?,?,?,?)", "a", at, "old", uint64(11), uint64(3), uint64(718), uint64(51)))
			})
			target, e := logstore.BuildForMigration(ctx, engine)
			require.NoError(t, e)
			native, e := logstore.BuildForMigration(ctx, "clickhouse")
			require.NoError(t, e)
			expect := func(s *logstore.Store, n, wantBytes int64) {
				t.Helper()
				r, e := s.Observability.ListAccessLogHourly(ctx, "a", at)
				require.NoError(t, e)
				require.Len(t, r, 1)
				require.Equal(t, n, r[0].RequestCount)
				require.Equal(t, wantBytes, r[0].BytesSent)
			}
			rr := func(id uint64, n uint64) m.NodeAccessLog {
				return m.NodeAccessLog{ID: id, NodeID: "a", Host: "old", StatusCode: 200, LoggedAt: at.Add(time.Minute), CreatedAt: at, BytesSent: n}
			}
			require.NoError(t, native.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{rr(1, 12)}))
			expect(native, 12, 730)
			require.NoError(t, logstore.BeginMigration(ctx))
			plan, e := logstore.PrepareAccessHourTransfer(ctx, native, target, at)
			require.NoError(t, e)
			require.NoError(t, target.AccessLogs.ImportNodeAccessLogs(ctx, []m.NodeAccessLog{rr(1, 12)}))
			require.NoError(t, plan.Apply(ctx))
			require.NoError(t, plan.Apply(ctx))
			require.NoError(t, plan.Verify(ctx))
			expect(target, 12, 730)
			require.NoError(t, logstore.FinishMigration(ctx, engine))
			require.NoError(t, target.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{rr(2, 13)}))
			expect(target, 13, 743)
			require.NoError(t, logstore.BeginMigration(ctx))
			reverse, e := logstore.PrepareAccessHourTransfer(ctx, target, native, at)
			require.NoError(t, e)
			_, e = native.AccessLogs.DeleteAll(ctx)
			require.NoError(t, e)
			require.NoError(t, native.AccessLogs.ImportNodeAccessLogs(ctx, []m.NodeAccessLog{rr(1, 12), rr(2, 13)}))
			require.NoError(t, reverse.Apply(ctx))
			require.NoError(t, reverse.Verify(ctx))
			expect(native, 13, 743)
			// Independent opaque history is not additive, even when counts happen to match.
			var hour any = at.Unix()
			if engine == "postgres" {
				hour = at
			}
			require.NoError(t, g.Exec("INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES(?,?,?,?,?,?,?)", "conflict", hour, "h", 1, 0, 4, 0).Error)
			require.NoError(t, db.ChConn.Exec(ctx, "INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES(?,?,?,?,?,?,?)", "conflict", at, "h", uint64(1), uint64(0), uint64(4), uint64(0)))
			_, e = logstore.PrepareAccessHourTransfer(ctx, target, native, at)
			require.ErrorContains(t, e, "overlapping legacy")
		})
	}
}

func TestRetainedPagerAndClone(t *testing.T) {
	g := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	prepareCHUpgrade(t, nil)
	at := time.Now().UTC().Truncate(time.Hour)
	cut := at.Add(-90 * 24 * time.Hour)
	in, e := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, e)
	out, e := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, e)
	require.NoError(t, db.ChConn.Exec(ctx, `INSERT INTO of_node_access_logs (id,node_id,host,logged_at,status_code,bytes_sent,request_length)
 SELECT number+1,'page',concat('host',toString(number)),?,200,20,3 FROM numbers(1003)`, at))
	require.NoError(t, db.ChConn.Exec(ctx, "INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES(?,?,?,?,?,?,?)", "expiry", cut, "expired", 1, 0, 10, 0))
	require.NoError(t, db.ChConn.Exec(ctx, "INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES(?,?,?,?,?,?,?)", "expiry", cut.Add(time.Hour), "keep", 1, 0, 19, 0))
	require.NoError(t, logstore.BeginMigration(ctx))
	plan, e := logstore.PrepareAccessHourTransfer(ctx, in, out, at)
	require.NoError(t, e)
	require.NoError(t, plan.Apply(ctx))
	require.NoError(t, plan.Verify(ctx))
	s, e := out.Observability.ListTrafficHourly(ctx, "page", at)
	require.NoError(t, e)
	require.Len(t, s, 1)
	require.EqualValues(t, 1003, s[0].RequestCount)
	r, e := out.Observability.ListAccessLogHourly(ctx, "expiry", time.Time{})
	require.NoError(t, e)
	require.Len(t, r, 1)
	require.Equal(t, "keep", r[0].Host)
	// Late arrival of an old foreign image cannot mask a newer image.
	var own string
	require.NoError(t, g.Raw("SELECT origin FROM of_access_hour_store").Row().Scan(&own))
	for _, n := range []uint64{5, 2, 5} {
		require.NoError(t, db.ChConn.Exec(ctx, `INSERT INTO of_access_hour_carry(hour_sec,node_id,host,origin,request_count,bytes_sent,owned_request_count,owned_bytes_sent)
 VALUES(?,?,?,?,?,?,?,?)`, at.Unix(), "late", "origin", own, n, n*12, n, n*12))
	}
	r, e = in.Observability.ListAccessLogHourly(ctx, "late", at)
	require.NoError(t, e)
	require.Len(t, r, 1)
	require.EqualValues(t, 5, r[0].RequestCount)
	require.EqualValues(t, 60, r[0].BytesSent)
	// An older backup reusing this identity cannot accept a foreign copy claiming
	// historically newer native data, even if that data would fit numerically.
	_, e = logstore.PrepareAccessHourTransfer(ctx, in, out, at)
	require.ErrorContains(t, e, "native destination has lost")
	var dup string
	require.NoError(t, db.ChConn.QueryRow(ctx, "SELECT origin FROM of_access_hour_store").Scan(&dup))
	require.NoError(t, g.Exec("UPDATE of_access_hour_store SET origin=?", dup).Error)
	_, e = logstore.PrepareAccessHourTransfer(ctx, in, out, at)
	require.ErrorContains(t, e, "cloned stores")
}
func TestCustomAccessViewRejectedBeforeDDL(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	prepareCHExpect(t, func() {
		require.NoError(t, db.ChConn.Exec(ctx, `ALTER TABLE of_access_log_hourly MODIFY TTL hour + INTERVAL 180 DAY`))
	}, false)
	var n uint64
	require.NoError(t, db.ChConn.QueryRow(ctx, "SELECT count() FROM system.columns WHERE database=currentDatabase() AND table='of_node_access_logs' AND name='rollup_input'").Scan(&n))
	require.Zero(t, n)
}

func TestAccessHourCountersNeverWrap(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	prepareCHUpgrade(t, nil)
	at := time.Now().UTC().Truncate(time.Hour)
	for range 3 {
		require.NoError(t, db.ChConn.Exec(ctx, `INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES(?,?,?,?,?,?,?)`, "overflow", at, "h", 1, 0, uint64(1<<63-1), 0))
	}
	require.NoError(t, db.ChConn.Exec(ctx, "OPTIMIZE TABLE of_access_log_hourly FINAL"))
	s, e := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, e)
	_, e = s.Observability.ListAccessLogHourly(ctx, "overflow", at)
	require.Error(t, e)
}
