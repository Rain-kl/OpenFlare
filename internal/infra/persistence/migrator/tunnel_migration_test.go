// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestLegacyFRPUpgradeMigration(t *testing.T) {
	upgradeDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	sqlDB, err := upgradeDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	gooseFS, err := fs.Sub(migrationFS, "goose/sqlite")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, gooseFS)
	require.NoError(t, err)

	ctx := context.Background()
	_, err = provider.UpTo(ctx, 202611230002)
	require.NoError(t, err)

	now := time.Now().UTC()
	// Seed legacy edge node (must survive), legacy FRP relay & client nodes (must be deleted)
	require.NoError(t, upgradeDB.Exec(`
		INSERT INTO of_nodes (node_id, name, node_type, engine, status, relay_bind_port, relay_vhost_http_port, created_at, updated_at)
		VALUES
			('edge-1', 'Edge Node 1', 'edge_node', 'pingora', 'online', 0, 0, ?, ?),
			('relay-1', 'Legacy Relay', 'tunnel_relay', 'openresty', 'online', 7000, 8080, ?, ?),
			('client-1', 'Legacy Tunnel', 'tunnel_client', 'openresty', 'online', 0, 0, ?, ?)
	`, now, now, now, now, now, now).Error)

	var legacyClientID int64
	require.NoError(t, upgradeDB.Raw(`SELECT id FROM of_nodes WHERE node_id = 'client-1'`).Scan(&legacyClientID).Error)
	require.NotZero(t, legacyClientID)

	// Seed legacy child records for FRP nodes and edge node
	require.NoError(t, upgradeDB.Exec(`
		INSERT INTO of_node_system_profiles (node_id, hostname, reported_at, created_at, updated_at)
		VALUES ('edge-1', 'edge-host', ?, ?, ?), ('relay-1', 'relay-host', ?, ?, ?), ('client-1', 'client-host', ?, ?, ?)
	`, now, now, now, now, now, now, now, now, now).Error)

	require.NoError(t, upgradeDB.Exec(`
		INSERT INTO of_node_health_events (node_id, event_type, severity, status, message, first_triggered_at, last_triggered_at, reported_at, created_at, updated_at)
		VALUES ('edge-1', 'ok', 'info', 'resolved', 'ok', ?, ?, ?, ?, ?), ('relay-1', 'frps_unhealthy', 'warning', 'active', 'down', ?, ?, ?, ?, ?)
	`, now, now, now, now, now, now, now, now, now, now).Error)

	require.NoError(t, upgradeDB.Exec(`
		INSERT INTO of_apply_logs (node_id, version, result, message, created_at)
		VALUES ('edge-1', 'v1', 'success', 'ok', ?), ('client-1', 'v1', 'success', 'ok', ?)
	`, now, now).Error)

	require.NoError(t, upgradeDB.Exec(`
		INSERT INTO of_node_obs_frps (id, node_id, captured_at, frps_connections, frps_proxy_count, frps_client_count, frps_proxies, created_at)
		VALUES (1, 'relay-1', ?, 1, 1, 1, '[]', ?)
	`, now, now).Error)

	require.NoError(t, upgradeDB.Exec(`
		INSERT INTO of_node_obs_frpc (id, node_id, captured_at, tunnel_status, connected_relays_count, created_at)
		VALUES (1, 'client-1', ?, 'online', 1, ?)
	`, now, now).Error)

	// Seed legacy tunnel proxy route + normal direct route
	require.NoError(t, upgradeDB.Exec(`
		INSERT INTO of_proxy_routes (site_name, origin_url, enabled, upstream_type, tunnel_node_id, tunnel_target_addr, tunnel_target_protocol, created_at, updated_at)
		VALUES
			('site-tunnel', '', 1, 'tunnel', ?, '127.0.0.1:8080', 'http', ?, ?),
			('site-direct', 'https://example.com', 1, 'direct', NULL, '', '', ?, ?)
	`, legacyClientID, now, now, now, now).Error)

	// Run remaining migrations to latest
	_, err = provider.Up(ctx)
	require.NoError(t, err)

	// Legacy FRP nodes deleted; edge node preserved
	var nodeIDs []string
	require.NoError(t, upgradeDB.Raw(`SELECT node_id FROM of_nodes ORDER BY node_id`).Scan(&nodeIDs).Error)
	assert.Equal(t, []string{"edge-1"}, nodeIDs)

	// Child tables cleaned for FRP nodes only
	var remainingProfiles int64
	require.NoError(t, upgradeDB.Raw(`SELECT COUNT(*) FROM of_node_system_profiles WHERE node_id IN ('relay-1', 'client-1')`).Scan(&remainingProfiles).Error)
	assert.Zero(t, remainingProfiles)

	var edgeProfiles int64
	require.NoError(t, upgradeDB.Raw(`SELECT COUNT(*) FROM of_node_system_profiles WHERE node_id = 'edge-1'`).Scan(&edgeProfiles).Error)
	assert.Equal(t, int64(1), edgeProfiles)

	// Legacy tunnel proxy route safely disabled and unlinked; direct route intact
	var tunnelEnabled bool
	var tunnelTargetAddr string
	var tunnelID *int64
	row := upgradeDB.Raw(`SELECT enabled, tunnel_target_addr, tunnel_id FROM of_proxy_routes WHERE site_name = 'site-tunnel'`).Row()
	require.NoError(t, row.Scan(&tunnelEnabled, &tunnelTargetAddr, &tunnelID))
	assert.False(t, tunnelEnabled)
	assert.Empty(t, tunnelTargetAddr)
	assert.Nil(t, tunnelID)

	var directEnabled bool
	require.NoError(t, upgradeDB.Raw(`SELECT enabled FROM of_proxy_routes WHERE site_name = 'site-direct'`).Scan(&directEnabled).Error)
	assert.True(t, directEnabled)

	// Legacy FRP tables, columns, triggers, and configs removed
	assert.False(t, upgradeDB.Migrator().HasTable("of_node_obs_frps"))
	assert.False(t, upgradeDB.Migrator().HasTable("of_node_obs_frpc"))
	assert.False(t, upgradeDB.Migrator().HasColumn("of_nodes", "relay_bind_port"))
	assert.False(t, upgradeDB.Migrator().HasColumn("of_nodes", "relay_vhost_http_port"))
	assert.False(t, upgradeDB.Migrator().HasColumn("of_proxy_routes", "tunnel_node_id"))
	assert.True(t, upgradeDB.Migrator().HasColumn("of_proxy_routes", "tunnel_id"))
	assert.True(t, upgradeDB.Migrator().HasColumn("of_proxy_routes", "tunnel_options_json"))

	var legacyConfigCount int64
	require.NoError(t, upgradeDB.Raw(`SELECT COUNT(*) FROM w_system_configs WHERE key IN ('relay_frps_web_ui_enabled', 'relay_frps_web_ui_port')`).Scan(&legacyConfigCount).Error)
	assert.Zero(t, legacyConfigCount)

	// Logical Tunnel tables remain after Relay retirement.
	for _, table := range []string{
		"of_tunnels",
		"of_tunnel_connectors",
		"of_tunnel_attachments",
		"of_tunnel_services",
	} {
		assert.True(t, upgradeDB.Migrator().HasTable(table), "expected table %s to exist", table)
	}

	assert.False(t, upgradeDB.Migrator().HasTable("of_tunnel_relay_pools"))
	assert.False(t, upgradeDB.Migrator().HasTable("of_tunnel_relays"))
}

func TestStandaloneRelayRetirement(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		testStandaloneRelayRetirement(t, sqlite.Open(":memory:"), dialectSqlite, "goose/sqlite")
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("OPENFLARE_TEST_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("OPENFLARE_TEST_POSTGRES_DSN is not set")
		}
		testStandaloneRelayRetirement(t, postgres.Open(dsn), dialectPostgres, "goose/postgres")
	})
}

func testStandaloneRelayRetirement(t *testing.T, dialector gorm.Dialector, dialect, directory string) {
	t.Helper()
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	if dialect == dialectPostgres {
		schema := fmt.Sprintf("tunnel_retirement_%d", time.Now().UnixNano())
		require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
		require.NoError(t, db.Exec("SET search_path TO "+schema).Error)
	}
	files, err := fs.Sub(migrationFS, directory)
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.Dialect(dialect), sqlDB, files)
	require.NoError(t, err)
	ctx := context.Background()
	_, err = provider.UpTo(ctx, 202612020045)
	require.NoError(t, err)

	var ownerID uint64
	require.NoError(t, db.Raw("SELECT id FROM w_users WHERE username = 'admin'").Scan(&ownerID).Error)
	require.NotZero(t, ownerID)
	require.NoError(t, db.Exec(`INSERT INTO of_tunnel_relays (id, relay_id, name) VALUES (45, 'old-relay', 'Old Relay')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_tunnels (id, tunnel_id, name, access_token, pool_id) VALUES
		(40, 'office', 'Office', 'office-token', 1),
		(41, 'idle', 'Idle', 'idle-token', 1),
		(49, 'already-on-edge', 'Already on Edge', 'edge-token', 1)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_tunnel_connectors (id, connector_id, tunnel_id, connected_relays_json)
		VALUES (42, 'office-connector', 40, '[{"relay_id":45}]')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_proxy_routes (id, site_name, origin_url, tunnel_id, upstream_type, enabled) VALUES (43, 'office-site', '', 40, 'tunnel', TRUE)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_tunnel_services (id, tunnel_id, name, service_type, relay_id, listen_port, target_addr, enabled)
		VALUES (44, 40, 'ssh', 'tcp', 45, 2222, 'localhost:22', TRUE),
		(51, 40, 'pool-selected', 'udp', 0, 5353, 'localhost:53', TRUE),
		(53, 40, 'disabled-relay', 'tcp', 45, 2223, 'localhost:23', FALSE)`).Error)
	now := time.Now().UTC()
	require.NoError(t, db.Exec(`INSERT INTO of_tunnel_attachments (id, tunnel_id, connector_id, relay_id, state, lease_expires_at)
		VALUES (46, 40, 'office-connector', 45, 'active', ?)`, now.Add(time.Hour)).Error)

	require.NoError(t, db.Exec(`INSERT INTO of_nodes (id, node_id, name, owner_user_id, engine, node_type) VALUES
		(47, 'edge-takeover', 'Edge Takeover', ?, 'pingora', 'edge_node'),
		(54, 'edge-conflict', 'Existing TCP service', ?, 'pingora', 'edge_node'),
		(55, 'edge-custom', 'Custom port', ?, 'pingora', 'edge_node'),
		(56, 'compute', 'Compute', ?, 'pingora', 'compute_node')`, ownerID, ownerID, ownerID, ownerID).Error)
	require.NoError(t, db.Exec("UPDATE of_nodes SET tunnel_ingress_port = 17443 WHERE id = 55").Error)
	require.NoError(t, db.Exec("UPDATE of_tunnels SET region_id = 0, owner_user_id = ? WHERE id = 49", ownerID).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_tunnel_services (id, tunnel_id, name, service_type, relay_id, edge_node_id, listen_port, target_addr)
		VALUES (50, 49, 'dns', 'udp', 45, 47, 5353, 'localhost:53'),
		(52, 49, 'regional', 'udp', 0, 0, 5354, 'localhost:54'),
		(57, 49, 'existing-tcp', 'tcp', 0, 54, 19944, 'localhost:22')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_tunnel_attachments
		(id, tunnel_id, connector_id, relay_id, edge_node_id, state, relay_verified_at, lease_expires_at)
		VALUES (48, 49, 'edge-connector', 0, 47, 'active', ?, ?)`, now, now.Add(time.Hour)).Error)

	// Use the Server's startup path against a live legacy route without any Edge attachment.
	report, err := runRelationalMigrations(db, dialect, dialect, directory)
	require.NoError(t, err)
	require.True(t, report.Applied)
	require.GreaterOrEqual(t, report.Version, int64(202612020048))
	report, err = runRelationalMigrations(db, dialect, dialect, directory)
	require.NoError(t, err)
	require.False(t, report.Applied)
	for _, table := range []string{"of_tunnel_relays", "of_tunnel_relay_pools"} {
		require.False(t, db.Migrator().HasTable(table))
	}
	require.False(t, db.Migrator().HasColumn("of_tunnels", "pool_id"))
	require.False(t, db.Migrator().HasColumn("of_tunnel_services", "relay_id"))
	require.False(t, db.Migrator().HasColumn("of_tunnel_attachments", "relay_id"))
	var preserved int64
	var ports []uint16
	require.NoError(t, db.Raw("SELECT tunnel_ingress_port FROM of_nodes WHERE id IN (47, 54, 55, 56) ORDER BY id").Scan(&ports).Error)
	require.Equal(t, []uint16{19944, 0, 17443, 0}, ports)
	for _, query := range []string{
		"SELECT COUNT(*) FROM of_tunnels WHERE id = 40 AND tunnel_id = 'office' AND access_token = 'office-token' AND enabled AND owner_user_id > 0 AND region_id = 0 AND config_revision = 2",
		"SELECT COUNT(*) FROM of_tunnels WHERE id = 41 AND owner_user_id > 0 AND region_id = 0",
		"SELECT COUNT(*) FROM of_tunnel_connectors WHERE id = 42 AND tunnel_id = 40 AND connector_id = 'office-connector' AND connected_relays_json = '[]'",
		"SELECT COUNT(*) FROM of_proxy_routes WHERE id = 43 AND tunnel_id = 40 AND enabled",
		"SELECT COUNT(*) FROM of_tunnel_services WHERE id = 50 AND enabled AND edge_node_id = 47",
		"SELECT COUNT(*) FROM of_tunnel_services WHERE id = 52 AND enabled AND edge_node_id = 0",
		"SELECT COUNT(*) FROM of_tunnels WHERE id = 49 AND config_revision = 1",
	} {
		require.NoError(t, db.Raw(query).Scan(&preserved).Error)
		require.EqualValues(t, 1, preserved, query)
	}
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM of_tunnel_services WHERE tunnel_id = 40").Scan(&preserved).Error)
	require.Zero(t, preserved, "old Relay listeners must be removed, including disabled listeners")
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM of_tunnel_attachments WHERE tunnel_id = 40").Scan(&preserved).Error)
	require.Zero(t, preserved)
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM of_tunnel_attachments WHERE id = 48 AND edge_node_id = 47 AND state = 'active'").Scan(&preserved).Error)
	require.EqualValues(t, 1, preserved)
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM w_system_configs WHERE key = 'relay_discovery_token'").Scan(&preserved).Error)
	require.Zero(t, preserved)
}
