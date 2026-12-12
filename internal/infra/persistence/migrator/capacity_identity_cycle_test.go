// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/jackc/pgx/v5"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestCapacityRawIdentityRollback(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"sqlite", "postgres", "clickhouse"} {
		t.Run(backend, func(t *testing.T) {
			name := fmt.Sprintf("capacity_cycle_%d", time.Now().UnixNano())
			var con *sql.DB
			dir, err := fs.Sub(migrationFS, "goose/"+backend)
			require.NoError(t, err)
			dialect := goose.DialectSQLite3
			switch backend {
			case "sqlite":
				g, e := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")))
				require.NoError(t, e)
				con, e = g.DB()
				require.NoError(t, e)
				t.Cleanup(func() { require.NoError(t, con.Close()) })
			case "postgres":
				dsn := os.Getenv("OPENFLARE_TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("no dedicated PostgreSQL fixture")
				}
				pc, e := pgx.ParseConfig(dsn)
				require.NoError(t, e)
				if ip := net.ParseIP(pc.Host); ip == nil || !ip.IsLoopback() {
					t.Skip("requires an isolated loopback PostgreSQL")
				}
				g, e := gorm.Open(postgres.Open(dsn))
				require.NoError(t, e)
				con, e = g.DB()
				require.NoError(t, e)
				con.SetMaxOpenConns(1)
				t.Cleanup(func() { require.NoError(t, con.Close()) })
				_, e = con.Exec("CREATE SCHEMA " + name)
				require.NoError(t, e)
				t.Cleanup(func() { _, e := con.Exec("DROP SCHEMA " + name + " CASCADE"); require.NoError(t, e) })
				_, e = con.Exec("SET search_path TO " + name)
				require.NoError(t, e)
				dialect = goose.DialectPostgres
			case "clickhouse":
				addr := os.Getenv("OPENFLARE_TEST_CLICKHOUSE_ADDR")
				if addr == "" {
					t.Skip("no dedicated ClickHouse fixture")
				}
				host, _, e := net.SplitHostPort(addr)
				require.NoError(t, e)
				if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
					t.Skip("requires an isolated loopback ClickHouse")
				}
				defaultDB := clickhouse.OpenDB(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default"}})
				t.Cleanup(func() { require.NoError(t, defaultDB.Close()) })
				_, e = defaultDB.Exec("CREATE DATABASE " + name)
				require.NoError(t, e)
				t.Cleanup(func() { _, e := defaultDB.Exec("DROP DATABASE " + name + " SYNC"); require.NoError(t, e) })
				con = clickhouse.OpenDB(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: name}})
				t.Cleanup(func() { require.NoError(t, con.Close()) })
				dir, e = fs.Sub(clickhouseMigrationFS, clickhouseMigrationDir)
				require.NoError(t, e)
				dialect = goose.DialectClickHouse
			}
			p, e := goose.NewProvider(dialect, con, dir, goose.WithDisableGlobalRegistry(true))
			require.NoError(t, e)
			clock := "CURRENT_TIMESTAMP"
			if backend == "clickhouse" {
				clock = "now()"
			}
			const version = 202612120020
			_, e = p.UpTo(ctx, version)
			require.NoError(t, e)
			// With no new identities an up/down/up does not fail on SQLite's ADD COLUMN.
			_, e = p.Down(ctx)
			require.NoError(t, e)
			_, e = con.Exec("INSERT INTO of_node_metric_snapshots (id,node_id,captured_at,created_at) VALUES(167,'old-id'," + clock + "," + clock + ")")
			require.NoError(t, e)
			_, e = p.UpTo(ctx, version)
			require.NoError(t, e)
			var old bool
			require.NoError(t, con.QueryRow("SELECT capacity_natural_identity FROM of_node_metric_snapshots WHERE id=167").Scan(&old))
			require.False(t, old)
			_, e = con.Exec("INSERT INTO of_node_metric_snapshots (id,node_id,captured_at,created_at,capacity_natural_identity) VALUES(168,'wire'," + clock + "," + clock + ",TRUE)")
			require.NoError(t, e)
			_, e = p.Down(ctx)
			require.Error(t, e)
			if backend == "clickhouse" {
				require.ErrorContains(t, e, "downgrade refused")
			} else {
				require.Contains(t, strings.ToLower(e.Error()), "check")
			}
			got, e := p.GetDBVersion(ctx)
			require.NoError(t, e)
			require.EqualValues(t, version, got)
			var identity int64
			require.NoError(t, con.QueryRow("SELECT sample_id FROM of_node_capacity_raw_input_projection WHERE node_id='wire'").Scan(&identity))
			require.Zero(t, identity)
			require.NoError(t, con.QueryRow("SELECT sample_id FROM of_node_capacity_raw_input_projection WHERE node_id='old-id'").Scan(&identity))
			require.EqualValues(t, 167, identity)
		})
	}
}
