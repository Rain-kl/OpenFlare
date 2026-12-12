//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"database/sql"
	"fmt"
	"io/fs"
	"net"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// Restrictive settings and access policies are valid operational configurations.
// An unattended upgrade must stop cleanly, never treat a filtered result as the
// complete measurement or copy it into a differently authorised table.
func TestCapacityOfflineProofOnRealClickHouse(t *testing.T) {
	addr := os.Getenv("OPENFLARE_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("dedicated ClickHouse fixture required")
	}
	host, _, e := net.SplitHostPort(addr)
	require.NoError(t, e)
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		t.Skip("only isolated loopback server")
	}
	ctx := t.Context()
	open := func(database, user string, settings clickhouse.Settings) *sql.DB {
		c := clickhouse.OpenDB(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: database, Username: user}, Settings: settings})
		t.Cleanup(func() { require.NoError(t, c.Close()) })
		return c
	}
	admin := open("default", "default", nil)
	suffix := time.Now().UnixNano()
	provider := func(c *sql.DB) *goose.Provider {
		sub, e := fs.Sub(clickhouseMigrationFS, clickhouseMigrationDir)
		require.NoError(t, e)
		g, e := goose.NewProvider(goose.DialectClickHouse, c, sub, goose.WithDisableGlobalRegistry(true))
		require.NoError(t, e)
		return g
	}
	for j, k := range []string{"limits", "locked", "policy", "future_grant", "verify_restart", "restored_extra", "covered_restart", "partly_expired"} {
		t.Run(k, func(t *testing.T) {
			dbname := fmt.Sprintf("test_cap_proof_%d_%d", suffix, j)
			exec := func(c *sql.DB, q string) { _, e := c.ExecContext(ctx, q); require.NoError(t, e) }
			exec(admin, "CREATE DATABASE "+dbname)
			t.Cleanup(func() { exec(admin, "DROP DATABASE "+dbname+" SYNC") })
			db := open(dbname, "default", nil)
			p := provider(db)
			_, e := p.UpTo(ctx, 202612050001)
			require.NoError(t, e)
			if k == "restored_extra" || k == "covered_restart" || k == "partly_expired" {
				insertRaw := func(id, rx int) {
					exec(db, fmt.Sprintf("INSERT INTO of_node_metric_snapshots(id,node_id,captured_at,created_at,cpu,net_total_down) VALUES (%d,'evid',toStartOfHour(now())-INTERVAL 2 HOUR + INTERVAL %d SECOND,now(),10,%d)", id, id, rx))
				}
				// Old-only and partly expired hours are legal: raw need not equal the old population.
				if k == "partly_expired" {
					exec(db, "INSERT INTO of_node_metric_capacity_hourly VALUES ('evid',toStartOfHour(now())-INTERVAL 2 HOUR,30,3,0,0,5,110,0,0,0,0,0,0)")
					insertRaw(1, 25)
					_, e = p.Up(ctx)
					require.NoError(t, e)
					var n int64
					require.NoError(t, db.QueryRowContext(ctx, "SELECT cpu_usage_count FROM of_node_capacity_hours FINAL WHERE baseline").Scan(&n))
					require.EqualValues(t, 4, n)
					return
				}
				for i, v := range []int{100, 110, 5, 25} {
					insertRaw(i+1, v)
				}
				if k == "restored_extra" {
					exec(db, "DETACH TABLE of_node_metric_capacity_hourly_mv SYNC")
					insertRaw(5, 150)
					exec(db, "ATTACH TABLE of_node_metric_capacity_hourly_mv")
					for i := 0; i < 2; i++ {
						_, e = provider(open(dbname, "default", nil)).Up(ctx)
						require.ErrorContains(t, e, "contradicts the old MV")
					}
				} else {
					_, e = p.UpTo(ctx, 202612120022)
					require.NoError(t, e)
					exec(db, "INSERT INTO of_node_capacity_samples SELECT * REPLACE(150 AS net_total_down) FROM of_node_capacity_samples FINAL LIMIT 1")
					_, e = provider(open(dbname, "default", nil)).Up(ctx)
					require.ErrorContains(t, e, "covered identities")
				}
				var count, highest int64
				require.NoError(t, db.QueryRowContext(ctx, "SELECT toInt64(sum(cpu_usage_count)),max(network_rx_max) FROM of_node_metric_capacity_hourly").Scan(&count, &highest))
				require.EqualValues(t, 4, count)
				require.EqualValues(t, 110, highest)
				if k == "restored_extra" {
					require.NoError(t, db.QueryRowContext(ctx, "SELECT toInt64(count()) FROM of_node_capacity_samples WHERE published_revision=1").Scan(&count))
					require.Zero(t, count)
				}
				return
			}
			rows := 2
			if k == "limits" {
				rows = 100000
			}
			exec(db, fmt.Sprintf("INSERT INTO of_node_metric_capacity_hourly SELECT concat('fixture-',toString(number)),toStartOfHour(now()),10,1,0,0,10,18,0,0,0,0,0,0 FROM numbers(%d)", rows))
			if k == "verify_restart" {
				_, e = p.UpTo(ctx, 202612120022)
				require.NoError(t, e)
				// New connection/publisher resumes after a prior successful seed. A damaged
				// published byte field must keep the old relation and its rows intact.
				exec(db, "INSERT INTO of_node_capacity_hours SELECT * REPLACE(revision+1 AS revision,network_rx_bytes+1 AS network_rx_bytes) FROM of_node_capacity_hours FINAL WHERE NOT baseline LIMIT 1")
				_, e = provider(open(dbname, "default", nil)).Up(ctx)
				require.ErrorContains(t, e, "payload")
			} else {
				subject := p
				switch k {
				case "limits":
					subject = provider(open(dbname, "default", clickhouse.Settings{"max_rows_to_read": 1000, "read_overflow_mode": "break"}))
				case "locked":
					user := os.Getenv("OPENFLARE_TEST_CH_DISTINCT_LOCKED_USER")
					if user == "" {
						t.Skip("locked profile not configured")
					}
					subject = provider(open(dbname, user, nil))
				case "policy":
					policy := "subset ON " + dbname + ".of_node_metric_capacity_hourly"
					exec(admin, "CREATE ROW POLICY "+policy+" FOR SELECT USING node_id='fixture-0' TO default")
					defer func() { exec(admin, "DROP ROW POLICY "+policy) }()
				case "future_grant":
					role := fmt.Sprintf("cap_future_%d", suffix)
					exec(admin, "CREATE ROLE "+role)
					defer func() { exec(admin, "DROP ROLE "+role) }()
					exec(admin, "GRANT SELECT ON "+dbname+".of_node_capacity* TO "+role)
				}
				_, e = subject.UpTo(ctx, 202612120020)
				require.Error(t, e)
				var n uint64
				require.NoError(t, db.QueryRowContext(ctx, "SELECT count() FROM system.tables WHERE database=currentDatabase() AND startsWith(name,'of_node_capacity_')").Scan(&n))
				require.Zero(t, n)
			}
			var kept uint64
			require.NoError(t, admin.QueryRowContext(ctx, "SELECT sum(rows) FROM system.parts WHERE active AND database=? AND table='of_node_metric_capacity_hourly'", dbname).Scan(&kept))
			require.EqualValues(t, rows, kept)
			if k == "limits" {
				_, e = provider(open(dbname, "default", nil)).Up(ctx)
				require.NoError(t, e)
				var captured uint64
				require.NoError(t, db.QueryRowContext(ctx, "SELECT count() FROM of_node_capacity_hours FINAL WHERE NOT baseline").Scan(&captured))
				require.EqualValues(t, rows, captured)
			}
		})
	}
}
