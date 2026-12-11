// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package access_hours_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
)

func TestAccessHourRetentionAcrossDST(t *testing.T) {
	g := testdb.OpenMigratedPostgres(t)
	sqlDB, e := g.DB()
	require.NoError(t, e)
	// The same UTC retention window crosses DST in *opposite* directions in
	// these two locations. Use a fixed test clock rather than the run date.
	ref := time.Date(2026, 12, 11, 3, 30, 0, 0, time.UTC)
	keep := ref.Truncate(time.Hour).Add(-2159 * time.Hour)
	expired := keep.Add(-time.Microsecond)
	for _, zone := range []string{"Australia/Sydney", "America/New_York", "Asia/Kathmandu"} {
		t.Run(zone, func(t *testing.T) {
			ctx := t.Context()
			tx, e := sqlDB.BeginTx(ctx, nil)
			require.NoError(t, e)
			defer tx.Rollback()
			_, e = tx.ExecContext(ctx, "CREATE SCHEMA access_hour_dst_fixture; SET LOCAL search_path TO access_hour_dst_fixture,pg_catalog")
			require.NoError(t, e)
			_, e = tx.ExecContext(ctx, "SELECT set_config('TimeZone',$1,true)", zone)
			require.NoError(t, e)
			_, e = tx.ExecContext(ctx, "CREATE FUNCTION now() RETURNS timestamptz LANGUAGE sql IMMUTABLE AS $$ SELECT '2026-12-11 03:30:00+00'::timestamptz $$")
			require.NoError(t, e)
			var clock time.Time
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT now()").Scan(&clock))
			require.True(t, ref.Equal(clock))
			_, e = tx.ExecContext(ctx, "CREATE TABLE of_node_access_logs(node_id text,host text,logged_at timestamptz,status_code int,bytes_sent bigint,request_length bigint)")
			require.NoError(t, e)
			insert := func(h string) {
				_, e := tx.ExecContext(ctx, "INSERT INTO of_node_access_logs (node_id,host,logged_at,status_code,bytes_sent,request_length) VALUES('n',$1,$2,200,12,3),('n',$1,$3,500,7,13)", h, keep, expired)
				require.NoError(t, e)
			}
			insert("existing")
			for _, name := range []string{"202612110010_align_access_hour_storage.sql", "202612110011_initialize_access_hour_source.sql"} {
				body, e := os.ReadFile(filepath.Join("../../../internal/infra/persistence/migrator/goose/postgres", name))
				require.NoError(t, e)
				up, _, found := strings.Cut(string(body), "-- +goose Down")
				require.True(t, found)
				_, e = tx.ExecContext(ctx, up)
				require.NoError(t, e)
			}
			insert("live")
			for _, h := range []string{"existing", "live"} {
				var n, owned, c int64
				var got time.Time
				require.NoError(t, tx.QueryRowContext(ctx, "SELECT count(*),min(hour),sum(request_count),sum(owned_request_count) FROM of_access_log_hourly WHERE host=$1", h).Scan(&c, &got, &n, &owned))
				require.EqualValues(t, 1, c)
				require.EqualValues(t, 1, n)
				require.True(t, keep.Equal(got))
				if h == "live" {
					require.EqualValues(t, 1, owned)
				} else {
					require.Zero(t, owned)
				}
			}
		})
	}
}
func TestAccessHourStoredKeyDomain(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		g := testdb.OpenMigratedSQLite(t)
		ctx := t.Context()
		now := time.Now().UTC().Truncate(time.Hour)
		require.Error(t, g.Exec("INSERT INTO of_access_hour_carry(hour_sec,node_id,host,origin,request_count) VALUES(?,?,?,?,1)", float64(now.Unix())+0.25, "n", "h", "11111111111111111111111111111111").Error)
		// SQLite's untrimmed date parser rounds .999999 into the next second.
		// Retain the offset, but trim the fraction before extracting the UTC hour.
		at := now.Add(-time.Microsecond)
		offset := time.FixedZone("x", 5*3600+45*60)
		require.NoError(t, g.Exec("INSERT INTO of_node_access_logs (id,node_id,host,logged_at) VALUES (1,'n','h',?)", at.In(offset).Format("2006-01-02 15:04:05.000000-07:00")).Error)
		s, e := logstore.BuildForMigration(ctx, "sqlite")
		require.NoError(t, e)
		rows, e := s.Observability.ListAccessLogHourly(ctx, "n", time.Time{})
		require.NoError(t, e)
		require.Len(t, rows, 1)
		require.Equal(t, at.Truncate(time.Hour).Unix(), rows[0].Hour.Unix())
	})
	t.Run("clickhouse-upgraded", func(t *testing.T) {
		testdb.OpenMigratedSQLite(t)
		prepareCHUpgrade(t, nil)
		require.Error(t, db.ChConn.Exec(t.Context(), "INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES(?,?,?,?,?,?,?)", "bad", time.Now().UTC().Truncate(time.Hour).Add(time.Minute), "h", 1, 0, 0, 0))
	})
	t.Run("clickhouse-existing", func(t *testing.T) {
		testdb.OpenMigratedSQLite(t)
		ctx := t.Context()
		prepareCHExpect(t, func() {
			require.NoError(t, db.ChConn.Exec(ctx, "INSERT INTO of_access_log_hourly(node_id,hour,host,request_count,error_count,bytes_sent,request_length) VALUES(?,?,?,?,?,?,?)", "existing", time.Now().UTC().Truncate(time.Hour).Add(time.Minute), "h", 1, 0, 0, 0))
		}, false)
		var n uint64
		require.NoError(t, db.ChConn.QueryRow(ctx, "SELECT count() FROM system.columns WHERE database=currentDatabase() AND table='of_node_access_logs' AND name='rollup_input'").Scan(&n))
		require.Zero(t, n)
		require.NoError(t, db.ChConn.QueryRow(ctx, "SELECT count() FROM of_access_log_hourly WHERE node_id='existing'").Scan(&n))
		require.EqualValues(t, 1, n)
	})
}
func TestBoundCombinedContributorsBeforeChangingDestination(t *testing.T) {
	g := testdb.OpenMigratedSQLite(t)
	prepareCHUpgrade(t, nil)
	ctx := t.Context()
	hour := time.Now().UTC().Truncate(time.Hour)
	const node = "many"
	require.NoError(t, g.Exec("INSERT INTO of_node_access_logs(id,node_id,host,logged_at) VALUES(1,?,?,?)", node, "h", hour).Error)
	require.NoError(t, db.ChConn.Exec(ctx, `INSERT INTO of_access_hour_carry(hour_sec,node_id,host,origin,request_count,owned_request_count)
      SELECT ?,?, 'h',leftPad(toString(number+1),32,'0'),1,1 FROM numbers(255)`, hour.Unix(), node))
	require.NoError(t, logstore.BeginMigration(ctx))
	src, e := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, e)
	dst, e := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, e)
	// Exactly 256 origins in the union (255 foreign + 1 local) is supported.
	_, e = logstore.PrepareAccessHourTransfer(ctx, src, dst, hour)
	require.NoError(t, e)
	require.NoError(t, db.ChConn.Exec(ctx, "INSERT INTO of_access_hour_carry(hour_sec,node_id,host,origin,request_count,owned_request_count) VALUES(?,?,?,?,?,?)", hour.Unix(), node, "h", fmt.Sprintf("%032d", 256), 1, 1))
	_, e = logstore.PrepareAccessHourTransfer(ctx, src, dst, hour)
	require.ErrorContains(t, e, "combined access hour")
	var n int64
	require.NoError(t, g.Raw("SELECT count(*) FROM of_access_hour_carry").Row().Scan(&n))
	require.Zero(t, n)
	require.NoError(t, g.Raw("SELECT request_count FROM of_access_log_hourly WHERE node_id=?", node).Row().Scan(&n))
	require.EqualValues(t, 1, n)
}
