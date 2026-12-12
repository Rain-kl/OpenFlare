// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"fmt"
	"io/fs"
	"net"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestClickHouseMigrationFilesEmbedded(t *testing.T) {
	entries, err := clickhouseMigrationFS.ReadDir(clickhouseMigrationDir)
	if err != nil {
		t.Fatalf("ReadDir(%q) error = %v", clickhouseMigrationDir, err)
	}
	if len(entries) == 0 {
		t.Fatal("expected embedded ClickHouse migrations, got none")
	}

	expected := map[string]bool{
		"202606190001_create_user_access_logs.sql": false,
		"202606200001_create_node_access_logs.sql": false,
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if _, ok := expected[entry.Name()]; ok {
			expected[entry.Name()] = true
		}
	}
	for name, found := range expected {
		if !found {
			t.Fatalf("expected %s in embedded migrations", name)
		}
	}
}

func TestClickHouseGooseDialect(t *testing.T) {
	if err := goose.SetDialect("clickhouse"); err != nil {
		t.Fatalf("SetDialect(clickhouse) error = %v", err)
	}
}

func TestMigrateClickHouseSkipsWhenDisabled(t *testing.T) {
	previousEnabled := config.Config.ClickHouse.Enabled
	config.Config.ClickHouse.Enabled = false
	t.Cleanup(func() {
		config.Config.ClickHouse.Enabled = previousEnabled
	})

	MigrateClickHouse()
}

func TestClickHouseLogSchemaMigration(t *testing.T) {
	addr := os.Getenv("OPENFLARE_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("set OPENFLARE_TEST_CLICKHOUSE_ADDR to a disposable loopback ClickHouse")
	}
	host, _, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	require.True(t, net.ParseIP(host).IsLoopback())
	ctx := t.Context()
	opts := clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Username: "default"}}
	admin, err := clickhouse.Open(&opts)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close()) })
	name := fmt.Sprintf("openflare_migration_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec(ctx, "CREATE DATABASE "+name))
	defer func() { require.NoError(t, admin.Exec(ctx, "DROP DATABASE "+name+" SYNC")) }()
	opts.Auth.Database = name
	sqlDB := clickhouse.OpenDB(&opts)
	defer func() { require.NoError(t, sqlDB.Close()) }()
	conn, err := clickhouse.Open(&opts)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	subFS, err := fs.Sub(clickhouseMigrationFS, clickhouseMigrationDir)
	require.NoError(t, err)
	gooseProvider, err := goose.NewProvider(goose.DialectClickHouse, sqlDB, subFS,
		goose.WithTableName(clickhouseGooseVersionTable), goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = gooseProvider.UpTo(ctx, 202612050001)
	require.NoError(t, err)
	require.NoError(t, conn.Exec(ctx, "INSERT INTO w_user_access_logs (id, path, created_at) VALUES (10, '/old-audit', toDateTime(1700000000))"))
	require.NoError(t, conn.Exec(ctx, "INSERT INTO of_node_access_logs (id, node_id, path, logged_at) VALUES (11, 'old-edge', '/old-access', now())"))
	require.NoError(t, conn.Exec(ctx, "INSERT INTO w_user_access_logs (id,path,created_at) VALUES (12,'/expired',now())"))
	require.NoError(t, conn.Exec(ctx, "DELETE FROM w_user_access_logs WHERE id=12 SETTINGS lightweight_deletes_sync=1"))
	untouchedTables := []struct{ name, fields string }{
		{"of_node_metric_snapshots", "(id, node_id, captured_at) VALUES (20, 'historical', now())"},
		{"of_node_ping_records", "(id, recorded_at) VALUES (20, now())"},
		{"of_network_quality_samples", "(id, captured_at) VALUES (20, now())"},
		{"of_dns_metric_snapshots", "(id, captured_at) VALUES (20, now())"},
		{"of_compute_metric_snapshots", "(id, captured_at) VALUES (20, now())"},
	}
	for _, table := range untouchedTables {
		require.NoError(t, conn.Exec(ctx, "INSERT INTO "+table.name+" "+table.fields))
	}

	previousConfig := config.Config.ClickHouse
	previousConn := db.ChConn
	defer func() {
		config.Config.ClickHouse = previousConfig
		db.SetChConnForTest(previousConn)
	}()
	config.Config.ClickHouse.Hosts = []string{addr}
	config.Config.ClickHouse.Database = name
	config.Config.ClickHouse.Username = "default"
	config.Config.ClickHouse.Password = ""
	config.Config.ClickHouse.DialTimeout = 5
	db.SetChConnForTest(conn)
	legacy, err := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, err)
	// No event table or parent counters exist until the migration runs.
	// Never accept this incomplete schema as a source for the new writer.
	err = legacy.AccessLogs.CheckAccessLogExport(ctx, time.Now())
	require.Error(t, err)
	require.Regexp(t, "request_id|detection_count|of_request_security_events", err.Error())
	const auditBackup = "w_user_access_logs__before_202612110100"

	require.NoError(t, conn.Exec(ctx, "CREATE TABLE "+auditBackup+" AS w_user_access_logs"))
	_, err = runClickHouseMigrations()
	require.ErrorContains(t, err, "ClickHouse access log backup is incomplete")
	var count uint64
	require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM of_node_access_logs").Scan(&count))
	require.EqualValues(t, 1, count)
	require.NoError(t, conn.Exec(ctx, "DROP TABLE "+auditBackup+" SYNC"))

	// A filtered connection must not publish a partial dataset even if
	// both the clone and the original appear to have matching row counts.
	policy := "hide_access ON " + name + ".of_node_access_logs"
	require.NoError(t, admin.Exec(ctx, "CREATE ROW POLICY "+policy+" FOR SELECT USING 0 TO default"))
	backupPolicy := policy + "__before_202612110100"
	require.NoError(t, admin.Exec(ctx, "CREATE ROW POLICY "+backupPolicy+" FOR SELECT USING 0 TO default"))
	_, err = runClickHouseMigrations()
	require.NoError(t, admin.Exec(ctx, "DROP ROW POLICY "+backupPolicy))
	require.NoError(t, admin.Exec(ctx, "DROP ROW POLICY "+policy))
	require.ErrorContains(t, err, "requires unfiltered history")
	require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM of_node_access_logs").Scan(&count))
	require.EqualValues(t, 1, count)

	first, err := runClickHouseMigrations()
	require.NoError(t, err)
	require.True(t, first.Applied)
	for _, table := range []string{"w_user_access_logs", "of_node_access_logs"} {
		require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM "+table).Scan(&count))
		require.EqualValues(t, 1, count, table)
	}
	for _, table := range untouchedTables {
		require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM "+table.name+" WHERE id=20").Scan(&count))
		require.EqualValues(t, 1, count, table.name)
	}
	var path string
	require.NoError(t, conn.QueryRow(ctx, "SELECT path FROM w_user_access_logs WHERE id=10").Scan(&path))
	require.Equal(t, "/old-audit", path)
	require.NoError(t, conn.QueryRow(ctx, "SELECT path FROM of_node_access_logs WHERE id=11").Scan(&path))
	require.Equal(t, "/old-access", path)
	require.NoError(t, conn.QueryRow(ctx, "SELECT toUInt64(sum(request_count)) FROM of_access_log_hourly WHERE node_id='old-edge'").Scan(&count))
	require.EqualValues(t, 1, count)

	store, err := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, err)
	require.NoError(t, store.AccessLogs.CheckAccessLogExport(ctx, time.Now()))
	at := time.Now().UTC().Truncate(time.Hour).Add(123456 * time.Microsecond)
	require.NoError(t, store.AccessLogs.BatchInsertNodeAccessLogs(ctx, []analytics.NodeAccessLog{
		{ID: 1, NodeID: "edge", LoggedAt: at, Host: "example.test", StatusCode: 503, TCPRTTUs: 4_294_967_295},
		{ID: 2, NodeID: "edge", LoggedAt: at.Add(-time.Microsecond), Host: "example.test"},
	}))
	logs, err := store.AccessLogs.List(ctx, model.OpenFlareAccessLogQuery{Since: at, NodeID: "edge"})
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Equal(t, at, logs[0].LoggedAt)
	require.EqualValues(t, 4_294_967_295, logs[0].TCPRTTUs)
	traffic, err := store.Observability.ListTrafficHourly(ctx, "edge", at.Truncate(time.Hour))
	require.NoError(t, err)
	require.Len(t, traffic, 1)
	require.EqualValues(t, 2, traffic[0].RequestCount)
	require.EqualValues(t, 1, traffic[0].ErrorCount)
	require.NoError(t, store.UserAccessLogs.BatchInsert(ctx, []analytics.UserAccessLog{
		{ID: 30, CreatedAt: at, Path: "/new-audit"},
		{ID: 31, CreatedAt: at.Add(time.Microsecond), Path: "/after"},
	}))
	audit, total, err := store.UserAccessLogs.List(ctx, analytics.AccessLogFilter{StartTime: &at, EndTime: &at}, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, audit, 1)
	require.Equal(t, at, audit[0].CreatedAt.UTC())
	require.NoError(t, store.UserAccessLogs.ValidateForExport(ctx))
	require.NoError(t, conn.Exec(ctx, "INSERT INTO w_user_access_logs (id, created_at) VALUES (30, now64())"))
	require.ErrorContains(t, store.UserAccessLogs.ValidateForExport(ctx), "IDs must be unique")

	second, err := runClickHouseMigrations()
	require.NoError(t, err)
	require.False(t, second.Applied)
	require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM of_node_access_logs").Scan(&count))
	require.EqualValues(t, 3, count)
}
