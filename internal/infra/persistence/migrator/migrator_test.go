// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/task"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpperf "github.com/Rain-kl/OpenFlare/internal/controlplane/performance"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	infrasettings "github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/performance"
	"github.com/alicebob/miniredis/v2"
	"github.com/pressly/goose/v3"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestTrustedProxyCIDRMigrationDefaultsMatchRenderer(t *testing.T) {
	want := edgeconfig.DefaultTrustedProxyCIDRs()
	if len(want) != 22 {
		t.Fatalf("renderer default contains %d proxy ranges, want 22", len(want))
	}
	for _, migrationPath := range []string{
		"goose/postgres/202610070005_add_openresty_trusted_proxy_cidrs.sql",
		"goose/sqlite/202610070005_add_openresty_trusted_proxy_cidrs.sql",
	} {
		migration, err := fs.ReadFile(migrationFS, migrationPath)
		if err != nil {
			t.Fatal(err)
		}
		seed, ok := strings.CutPrefix(string(migration), "-- +goose Up\nINSERT INTO w_system_configs (key, value, type, visibility, description, created_at, updated_at)\nVALUES ('openresty_trusted_proxy_cidrs', '")
		if !ok {
			t.Fatalf("%s does not contain the expected CIDR seed", migrationPath)
		}
		seed, _, ok = strings.Cut(seed, "', 'business'")
		if !ok {
			t.Fatalf("%s CIDR seed value is malformed", migrationPath)
		}
		var got []string
		if err := json.Unmarshal([]byte(seed), &got); err != nil {
			t.Fatalf("decode %s CIDR seed: %v", migrationPath, err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s CIDR seed differs from renderer default", migrationPath)
		}
	}
}

func TestGooseMigrationVersionsAreUniquePerDialect(t *testing.T) {
	for _, dir := range []string{"goose/postgres", "goose/sqlite"} {
		files, err := fs.Glob(migrationFS, dir+"/*.sql")
		if err != nil {
			t.Fatalf("glob %s migrations: %v", dir, err)
		}

		versions := make(map[string]string, len(files))
		for _, file := range files {
			name := strings.TrimPrefix(file, dir+"/")
			version, _, ok := strings.Cut(name, "_")
			if !ok {
				t.Errorf("migration %q does not include a version prefix", file)
				continue
			}
			if previous, exists := versions[version]; exists {
				t.Errorf("%s has duplicate migration version %s in %q and %q", dir, version, previous, name)
				continue
			}
			versions[version] = name
		}
	}
}

func TestMigrateInitializesSQLiteDatabase(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("gorm.Open(sqlite) error = %v", err)
	}

	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run() error = %v", err)
	}
	redisClient := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
		MaintNotificationsConfig: &maintnotifications.Config{
			Mode: maintnotifications.ModeDisabled,
		},
	})

	previousDBEnabled := config.Config.Database.Enabled
	config.Config.Database.Enabled = false
	db.SetDB(sqliteDB)
	t.Cleanup(func() {
		config.Config.Database.Enabled = previousDBEnabled
		db.SetDB(nil)
		_ = redisClient.Close()
		mr.Close()
	})

	Migrate()
	assertScheduleLogDefaults(t)

	ctx := context.Background()
	ofcPolicy, err := infrasettings.GetAdminSystemConfigByKey(ctx, model.ConfigKeyOFCPolicy)
	require.NoError(t, err)
	require.Equal(t, "system", ofcPolicy.Type)
	require.Zero(t, ofcPolicy.Visibility)
	require.JSONEq(t, "{}", ofcPolicy.Value)
	assertWAFWhitelistTriggers(t, ctx)
	policies, _, err := cpperf.ListPolicies(ctx)
	if err != nil || len(policies) != 4 {
		t.Fatalf("performance policy seeds: %v, %v", policies, err)
	}
	for index, policy := range policies[:3] {
		resolved, err := performance.Decode(policy.SettingsJSON)
		if err != nil || policy.IsDefault() || resolved["threads"] != []int{1, 2, 4}[index] {
			t.Fatalf("invalid preset %s: %v", policy.Name, err)
		}
	}
	defaultPolicy := policies[3]
	resolved, err := performance.Decode(defaultPolicy.SettingsJSON)
	if err != nil || !defaultPolicy.IsDefault() || resolved["threads_auto"] != true {
		t.Fatalf("invalid default performance policy: %v, %v", defaultPolicy, err)
	}
	for _, node := range []cpnode.OpenFlareNode{
		{NodeID: "test-pingora", Name: "Pingora", Engine: "pingora"},
		{NodeID: "test-compute", Name: "Compute", NodeType: cpnode.OpenFlareComputeNodeType, Engine: "pingora"},
	} {
		if err := cpnode.CreateNode(ctx, &node); err != nil {
			t.Fatal(err)
		}
	}
	id := policies[0].ID
	if err := cpperf.AssignPolicy(ctx, id, []string{"test-pingora"}); err != nil {
		t.Fatal(err)
	}
	if err := cpperf.AssignPolicy(ctx, id, []string{"test-compute"}); !errors.Is(err, cpperf.ErrInvalidPerformancePolicyNodes) {
		t.Fatalf("expected invalid node assignment, got %v", err)
	}
	if _, err := cpperf.GetNodePolicy(ctx, "test-pingora"); err != nil {
		t.Fatalf("rejected bulk assignment removed a valid assignment: %v", err)
	}
	if err := cpperf.DeletePolicy(ctx, id); err != nil {
		t.Fatal(err)
	}
	settings, err := cpperf.GetNodePolicy(ctx, "test-pingora")
	if err != nil || settings != defaultPolicy.SettingsJSON {
		t.Fatalf("expected node to inherit the default policy, got %q, %v", settings, err)
	}
	if _, err := cpperf.GetNodePolicy(ctx, "test-compute"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("non-edge node was eligible for a performance policy: %v", err)
	}

	var trustedProxyConfig model.SystemConfig
	if err := sqliteDB.Where("key = ?", model.ConfigKeyEdgeTrustedProxyCIDRs).First(&trustedProxyConfig).Error; err != nil {
		t.Fatalf("Migrate() trusted proxy CIDR config error = %v", err)
	}
	var trustedProxyCIDRs []string
	if err := json.Unmarshal([]byte(trustedProxyConfig.Value), &trustedProxyCIDRs); err != nil {
		t.Fatalf("decode trusted proxy CIDR config: %v", err)
	}
	if !slices.Equal(trustedProxyCIDRs, edgeconfig.DefaultTrustedProxyCIDRs()) {
		t.Errorf("Migrate() trusted proxy CIDRs = %#v, want default Cloudflare ranges", trustedProxyCIDRs)
	}

	var logMigrationConfig model.SystemConfig
	if err := sqliteDB.Where("key = ?", model.ConfigKeyLogDBMigration).First(&logMigrationConfig).Error; err != nil {
		t.Fatalf("Migrate() log migration config error = %v", err)
	}
	if logMigrationConfig.Value != "" || logMigrationConfig.Type != "system" || logMigrationConfig.Visibility != model.ConfigVisibilityHidden {
		t.Errorf("Migrate() log migration config = %+v, want an empty hidden system config", logMigrationConfig)
	}

	var networkQualityConfig model.SystemConfig
	if err := sqliteDB.Where("key = ?", model.ConfigKeyNetworkQualityEnabled).First(&networkQualityConfig).Error; err != nil {
		t.Fatalf("Migrate() network quality config error = %v", err)
	}
	if networkQualityConfig.Value != "false" || networkQualityConfig.Type != "business" || networkQualityConfig.Visibility != model.ConfigVisibilityVisible {
		t.Errorf("Migrate() network quality config = %+v, want default false visible business config", networkQualityConfig)
	}

	var inboxForwardingConfig model.SystemConfig
	if err := sqliteDB.Where("key = ?", model.ConfigKeyPushInboxForwardingPolicy).First(&inboxForwardingConfig).Error; err != nil {
		t.Fatalf("Migrate() inbox forwarding config error = %v", err)
	}
	if inboxForwardingConfig.Value != `{"enabled":false,"routes":[]}` || inboxForwardingConfig.Type != "system" || inboxForwardingConfig.Visibility != model.ConfigVisibilityHidden {
		t.Errorf("Migrate() inbox forwarding config = %+v, want default disabled hidden system config", inboxForwardingConfig)
	}
	for _, table := range []string{"w_inbox_messages", "w_inbox_recipients"} {
		if !sqliteDB.Migrator().HasTable(table) {
			t.Errorf("Migrate() did not create %s", table)
		}
	}

	var adminCount int64
	if err := sqliteDB.Table("w_users").Where("username = ?", "admin").Count(&adminCount).Error; err != nil {
		t.Fatalf("Migrate() count admin user error = %v", err)
	}
	if adminCount != 1 {
		t.Errorf("Migrate() admin user count = %d, want %d", adminCount, 1)
	}

	var templateCount int64
	if err := sqliteDB.Table("w_templates").Count(&templateCount).Error; err != nil {
		t.Fatalf("Migrate() count templates error = %v", err)
	}
	if templateCount != 2 {
		t.Errorf("Migrate() templates count = %d, want %d", templateCount, 2)
	}

	if !sqliteDB.Migrator().HasTable("of_pages_project_sources") {
		t.Error("Migrate() did not create of_pages_project_sources")
	}
	if !sqliteDB.Migrator().HasTable("of_pages_project_source_runtime") {
		t.Error("Migrate() did not create of_pages_project_source_runtime")
	}
	var sourceRevisionIndexSQL string
	require.NoError(t, sqliteDB.Raw(
		"SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?",
		"idx_of_pages_deployments_source_revision",
	).Scan(&sourceRevisionIndexSQL).Error)
	assert.Contains(t, strings.ToUpper(sourceRevisionIndexSQL), "WHERE SOURCE_IDENTITY IS NOT NULL AND SOURCE_REVISION IS NOT NULL")
	var pagesScanSchedule model.Schedule
	require.NoError(t, sqliteDB.Where("task_type = ?", "of_pages_source_scan").Take(&pagesScanSchedule).Error)
	assert.Equal(t, uint64(105), pagesScanSchedule.ID)
	assert.Equal(t, "OpenFlare Pages 部署源扫描", pagesScanSchedule.Name)
	assert.Equal(t, "0 0 * * *", pagesScanSchedule.Cron)
	assert.Equal(t, "{}", pagesScanSchedule.Payload)
	assert.True(t, pagesScanSchedule.IsActive)

	if !sqliteDB.Migrator().HasTable("of_zones") {
		t.Error("Migrate() did not create of_zones")
	}
	if !sqliteDB.Migrator().HasTable("of_zone_domains") {
		t.Error("Migrate() did not create of_zone_domains")
	}
	for _, table := range []string{
		"of_pow_policies",
		"of_cf_connections",
		"of_cf_pointing_groups",
		"of_cf_pointing_members",
		"of_network_quality_samples",
		"of_network_quality_matrix",
		"of_as_topology_edges",
		"of_traceroute_records",
	} {
		if !sqliteDB.Migrator().HasTable(table) {
			t.Errorf("Migrate() did not create %s", table)
		}
	}
	for _, col := range []string{"geo_source", "owner_user_id", "edge_status", "edge_message", "edge_connections", "restart_edge_requested", "capacity_bandwidth_mbps", "capacity_connections", "capacity_weight", "ofc_peer_port", "ofc_peer_certificate"} {
		if !sqliteDB.Migrator().HasColumn("of_nodes", col) {
			t.Errorf("Migrate() did not create of_nodes.%s", col)
		}
	}
	for _, oldCol := range []string{"network_group", "openresty_status", "openresty_message", "openresty_connections", "restart_openresty_requested"} {
		if sqliteDB.Migrator().HasColumn("of_nodes", oldCol) {
			t.Errorf("Migrate() should have removed of_nodes.%s", oldCol)
		}
	}
	for _, oldCol := range []string{"source_version", "main_config", "rendered_config"} {
		if sqliteDB.Migrator().HasColumn("of_config_versions", oldCol) {
			t.Errorf("Migrate() should have removed of_config_versions.%s", oldCol)
		}
	}
	for _, table := range []string{
		"of_node_tags",
		"of_node_tag_bindings",
		"of_dns_instances",
		"of_dns_policies",
		"of_dns_metric_snapshots",
	} {
		if !sqliteDB.Migrator().HasTable(table) {
			t.Errorf("Migrate() did not create %s", table)
		}
	}
	for _, col := range []string{"smartdns_policy_id", "smartdns_target_host"} {
		if !sqliteDB.Migrator().HasColumn("of_cf_pointing_groups", col) {
			t.Errorf("Migrate() did not create of_cf_pointing_groups.%s", col)
		}
	}
	var seededTagCount int64
	require.NoError(t, sqliteDB.Model(&fixtures.OpenFlareNodeTag{}).Count(&seededTagCount).Error)
	if seededTagCount != 0 {
		t.Errorf("legacy seeded node tag count = %d, want 0 after cleanup", seededTagCount)
	}
	var seededPolicyCount int64
	require.NoError(t, sqliteDB.Table("of_dns_policies").Count(&seededPolicyCount).Error)
	if seededPolicyCount < 2 {
		t.Errorf("seeded smartdns policy count = %d, want >= 2", seededPolicyCount)
	}
	if sqliteDB.Migrator().HasTable("of_node_edge_health") {
		t.Error("Migrate() should have dropped of_node_edge_health")
	}
	if sqliteDB.Migrator().HasTable("of_exec_tasks") {
		t.Error("Migrate() should have dropped of_exec_tasks")
	}
	if sqliteDB.Migrator().HasTable("of_exec_task_results") {
		t.Error("Migrate() should have dropped of_exec_task_results")
	}
	for _, col := range []string{
		"client_region", "ip_family", "stats_version", "rtt_hist",
		"prefix_sketch", "distinct_prefix_count", "client_lat", "client_lon",
		"geo_accuracy_km", "geo_source",
	} {
		if !sqliteDB.Migrator().HasColumn("of_network_quality_samples", col) {
			t.Errorf("Migrate() did not create of_network_quality_samples.%s", col)
		}
	}
	for _, col := range []string{
		"client_region", "ip_family", "aggregation_level", "stats_version",
		"probe_rtt_p50_ms", "probe_loss_rate", "probe_sample_count", "probe_proto",
		"rtt_ewma_ms", "distinct_prefix_count", "geo_base_rtt_ms",
		"geo_accuracy_km", "geo_source", "geo_confidence", "measurement_source",
		"last_observed_at",
		"observed_rtt_ms", "short_rtt_p50_ms", "short_rtt_p95_ms", "short_sample_count",
		"quality_state", "consecutive_good_windows", "explore_priority",
	} {
		if !sqliteDB.Migrator().HasColumn("of_network_quality_matrix", col) {
			t.Errorf("Migrate() did not create of_network_quality_matrix.%s", col)
		}
	}
	if !sqliteDB.Migrator().HasIndex(&fixtures.OpenFlareNetworkQualityMatrix{}, "uidx_of_nq_matrix_node_asn_geo_v2") {
		t.Error("Migrate() did not create uidx_of_nq_matrix_node_asn_geo_v2")
	}
	if !sqliteDB.Migrator().HasTable(&fixtures.OpenFlareProbeTarget{}) {
		t.Error("Migrate() did not create of_probe_targets")
	}
	if !sqliteDB.Migrator().HasTable(&fixtures.OpenFlareProbeTargetState{}) {
		t.Error("Migrate() did not create of_probe_target_states")
	}
	if !sqliteDB.Migrator().HasIndex(&fixtures.OpenFlareProbeTarget{}, "uidx_of_probe_targets_ip_proto_port") {
		t.Error("Migrate() did not create uidx_of_probe_targets_ip_proto_port")
	}
	if !sqliteDB.Migrator().HasIndex(&fixtures.OpenFlareProbeTargetState{}, "uidx_of_probe_target_states_node_target") {
		t.Error("Migrate() did not create uidx_of_probe_target_states_node_target")
	}
	var anchorCount int64
	require.NoError(t, sqliteDB.Model(&fixtures.OpenFlareProbeTarget{}).Where("target_type = ? AND anycast_status = ?", networkquality.ProbeTargetTypeAnchor, "confirmed").Count(&anchorCount).Error)
	if anchorCount < 4 {
		t.Errorf("seeded confirmed anchor probe target count = %d, want >= 4", anchorCount)
	}
	if !sqliteDB.Migrator().HasColumn("of_cf_connections", "authorization") {
		t.Error("Migrate() did not create of_cf_connections.authorization")
	}
	if sqliteDB.Migrator().HasTable("of_managed_domains") {
		t.Error("Migrate() should drop of_managed_domains after phase-2 cleanup")
	}
	if sqliteDB.Migrator().HasColumn(&fixtures.ProxyRoute{}, "domain") {
		t.Error("Migrate() should drop of_proxy_routes.domain after phase-2 cleanup")
	}
	if sqliteDB.Migrator().HasColumn(&fixtures.ProxyRoute{}, "domains") {
		t.Error("Migrate() should drop of_proxy_routes.domains after phase-2 cleanup")
	}
	if sqliteDB.Migrator().HasColumn(&fixtures.ProxyRoute{}, "cert_id") {
		t.Error("Migrate() should drop of_proxy_routes.cert_id after phase-2 cleanup")
	}
	if sqliteDB.Migrator().HasColumn(&fixtures.ProxyRoute{}, "cert_ids") {
		t.Error("Migrate() should drop of_proxy_routes.cert_ids after phase-2 cleanup")
	}
	if sqliteDB.Migrator().HasColumn(&fixtures.ProxyRoute{}, "domain_cert_ids") {
		t.Error("Migrate() should drop of_proxy_routes.domain_cert_ids after phase-2 cleanup")
	}

	zone := fixtures.Zone{Domain: "example.com"}
	if err := sqliteDB.Create(&zone).Error; err != nil {
		t.Fatalf("Migrate() create Zone error = %v", err)
	}
	if err := sqliteDB.Create(&fixtures.Zone{Domain: zone.Domain}).Error; err == nil {
		t.Error("Migrate() allowed duplicate of_zones.domain")
	}

	domain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: "api.example.com"}
	if err := sqliteDB.Create(&domain).Error; err != nil {
		t.Fatalf("Migrate() create ZoneDomain error = %v", err)
	}
	if err := sqliteDB.Create(&fixtures.ZoneDomain{ZoneID: zone.ID, Domain: domain.Domain}).Error; err == nil {
		t.Error("Migrate() allowed duplicate of_zone_domains.domain")
	}

	if err := sqliteDB.Exec(`INSERT INTO of_cf_pointing_members
		(group_id, zone_domain_id, proxied, cf_zone_id, cf_record_id, desired_ip, sync_status, last_error)
		VALUES (?, ?, ?, '', '', '', 'pending', '')`, 1, domain.ID, false).Error; err != nil {
		t.Fatalf("Migrate() insert Cloudflare member error = %v", err)
	}
	if err := sqliteDB.Exec(`INSERT INTO of_cf_pointing_members
		(group_id, zone_domain_id, proxied, cf_zone_id, cf_record_id, desired_ip, sync_status, last_error)
		VALUES (?, ?, ?, '', '', '', 'pending', '')`, 2, domain.ID, false).Error; err == nil {
		t.Error("Migrate() allowed duplicate of_cf_pointing_members.zone_domain_id")
	}
}

func assertScheduleLogDefaults(t *testing.T) {
	t.Helper()
	schedules, err := task.ListSchedules(t.Context())
	require.NoError(t, err)
	var failureOnlyTypes []string
	for _, schedule := range schedules {
		if schedule.HideSuccessLog {
			failureOnlyTypes = append(failureOnlyTypes, schedule.TaskType)
		}
	}
	assert.ElementsMatch(t, []string{
		"of_waf_ip_group_sync",
		"of_uptime_kuma_sync",
		"of_netintel_sync",
		"of_netquality_rollup",
		"of_netquality_probe",
		"of_dns_account_refresh",
		"of_automation_cleanup",
		"of_pages_ofpd_backfill",
		"of_intelligence_analysis",
	}, failureOnlyTypes)
}

func TestCloudflarePointingPostgresMigrationQuotesAuthorizationColumn(t *testing.T) {
	content, err := migrationFS.ReadFile("goose/postgres/202608070001_baseline_v3_5_0_schema.sql")
	if err != nil {
		t.Fatalf("read baseline PostgreSQL migration: %v", err)
	}
	if !strings.Contains(string(content), `"authorization" TEXT NOT NULL DEFAULT ''`) {
		t.Error("Cloudflare pointing PostgreSQL migration must quote reserved column authorization")
	}
}

func TestBaselineRejectsPreV350Database(t *testing.T) {
	g, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := g.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	require.NoError(t, g.Exec(`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`).Error)
	require.NoError(t, g.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (202608060002, 1)`).Error)

	_, err = runRelationalMigrations(g, "SQLite", dialectSqlite, "goose/sqlite")
	require.ErrorContains(t, err, "older than the v3.5.0 baseline")
}

func TestMigrateClearsStaleSystemConfigCache(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("gorm.Open(sqlite) error = %v", err)
	}

	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run() error = %v", err)
	}
	redisClient := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	previousDBEnabled := config.Config.Database.Enabled
	previousRedis := db.Redis
	config.Config.Database.Enabled = false
	db.SetDB(sqliteDB)
	db.Redis = redisClient
	t.Cleanup(func() {
		config.Config.Database.Enabled = previousDBEnabled
		db.SetDB(nil)
		db.Redis = previousRedis
		_ = redisClient.Close()
		mr.Close()
	})

	staleConfig := model.SystemConfig{
		Key:   model.ConfigKeyEmailLoginVerificationEnabled,
		Value: "true",
		Type:  "system",
	}
	if err := db.HSetJSON(context.Background(), infrasettings.SystemConfigRedisHashKey, model.ConfigKeyEmailLoginVerificationEnabled, &staleConfig); err != nil {
		t.Fatalf("HSetJSON() error = %v", err)
	}

	Migrate()

	exists, err := db.Redis.Exists(context.Background(), db.PrefixedKey(infrasettings.SystemConfigRedisHashKey)).Result()
	if err != nil {
		t.Fatalf("Redis.Exists() error = %v", err)
	}
	if exists != 0 {
		t.Fatalf("system config cache exists = %d, want 0", exists)
	}

	enabled, err := infrasettings.GetBoolByKey(context.Background(), model.ConfigKeyEmailLoginVerificationEnabled)
	if err != nil {
		t.Fatalf("GetBoolByKey(%s) error = %v", model.ConfigKeyEmailLoginVerificationEnabled, err)
	}
	if enabled {
		t.Fatalf("GetBoolByKey(%s) = true, want false", model.ConfigKeyEmailLoginVerificationEnabled)
	}
}

func TestNodeQuarantineAndCertDeliveryMigrations(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	sqlDB, err := sqliteDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		db.SetDB(nil)
		_ = sqlDB.Close()
	})

	previousDBEnabled := config.Config.Database.Enabled
	config.Config.Database.Enabled = false
	db.SetDB(sqliteDB)
	t.Cleanup(func() { config.Config.Database.Enabled = previousDBEnabled })

	result := Migrate()
	require.True(t, result.Applied)

	assert.True(t, sqliteDB.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "quarantined_at"))
	assert.True(t, sqliteDB.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "quarantine_reason"))
	assert.True(t, sqliteDB.Migrator().HasIndex(&fixtures.OpenFlareNode{}, "idx_of_nodes_quarantined_at"))
	assert.True(t, sqliteDB.Migrator().HasTable("of_node_cert_deliveries"))
	assert.True(t, sqliteDB.Migrator().HasIndex("of_node_cert_deliveries", "idx_of_node_cert_deliveries_unique"))

	scrubDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	scrubSQLDB, err := scrubDB.DB()
	require.NoError(t, err)
	scrubSQLDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = scrubSQLDB.Close() })

	gooseFS, err := fs.Sub(migrationFS, "goose/sqlite")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, scrubSQLDB, gooseFS)
	require.NoError(t, err)

	ctx := context.Background()
	_, err = provider.UpTo(ctx, 202611230001)
	require.NoError(t, err)

	var beforeRevision int64
	require.NoError(t, scrubDB.Raw("SELECT source_revision FROM of_edge_snapshot_state WHERE id = 1").Scan(&beforeRevision).Error)

	dirtyVersion := "legacy-v3"
	require.NoError(t, scrubDB.Exec(`
		INSERT INTO of_config_versions (version, snapshot_json, main_config, rendered_config, support_files_json, checksum, payload_checksum, engine, created_by)
		VALUES (?, ?, '', '', ?, ?, ?, 'pingora', 'test')
	`, dirtyVersion, `{"snapshot":{}}`, `[{"path":"1.key","content":"-----BEGIN PRIVATE KEY-----\nsecret\n-----END PRIVATE KEY-----\n"}]`, "legacy-sum", "legacy-payload-sum").Error)

	_, err = provider.UpTo(ctx, 202611230002)
	require.NoError(t, err)

	var scrubbed fixtures.ConfigVersion
	require.NoError(t, scrubDB.Where("version = ?", dirtyVersion).First(&scrubbed).Error)
	assert.Equal(t, "[]", scrubbed.SupportFilesJSON)
	assert.Empty(t, scrubbed.PayloadChecksum)

	var afterRevision int64
	require.NoError(t, scrubDB.Raw("SELECT source_revision FROM of_edge_snapshot_state WHERE id = 1").Scan(&afterRevision).Error)
	assert.Equal(t, beforeRevision+1, afterRevision)
}

func assertWAFWhitelistTriggers(t *testing.T, ctx context.Context) {
	t.Helper()
	before, _, err := publication.SiteRevisions(ctx)
	require.NoError(t, err)
	entry := &cpsecurity.WAFWhitelistEntry{Domain: "example.test", PathMatch: "prefix", Path: "/public/"}
	require.NoError(t, cpsecurity.SaveWAFWhitelistEntry(ctx, entry))
	entry.Path = "/webhooks/"
	require.NoError(t, cpsecurity.SaveWAFWhitelistEntry(ctx, entry))
	require.NoError(t, cpsecurity.DeleteWAFWhitelistEntry(ctx, entry.ID))
	after, _, err := publication.SiteRevisions(ctx)
	require.NoError(t, err)
	require.Equal(t, before+3, after)
}

func TestRetireNetIntelBGPToolsUserAgentMigration(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	sqlDB, err := sqliteDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	gooseFS, err := fs.Sub(migrationFS, "goose/sqlite")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, gooseFS)
	require.NoError(t, err)

	ctx := context.Background()
	_, err = provider.UpTo(ctx, 202612080001)
	require.NoError(t, err)

	var beforeCount int64
	require.NoError(t, sqliteDB.Raw("SELECT COUNT(*) FROM w_system_configs WHERE key = ?", "netintel_bgptools_user_agent").Scan(&beforeCount).Error)
	assert.Equal(t, int64(1), beforeCount)

	_, err = provider.Up(ctx)
	require.NoError(t, err)

	var afterCount int64
	require.NoError(t, sqliteDB.Raw("SELECT COUNT(*) FROM w_system_configs WHERE key = ?", "netintel_bgptools_user_agent").Scan(&afterCount).Error)
	assert.Zero(t, afterCount)
}

func TestOpenRestyColumnRenameAndCleanupMigration(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	sqlDB, err := sqliteDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	gooseFS, err := fs.Sub(migrationFS, "goose/sqlite")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, gooseFS)
	require.NoError(t, err)

	ctx := context.Background()
	_, err = provider.UpTo(ctx, 202612090001)
	require.NoError(t, err)

	require.NoError(t, sqliteDB.Exec(`
		INSERT INTO of_nodes (node_id, name, node_type, engine, status, openresty_status, openresty_message, openresty_connections, restart_openresty_requested)
		VALUES ('edge-keep', 'Edge Keep', 'edge_node', 'pingora', 'online', 'healthy', 'serving', 42, 1)
	`).Error)
	require.NoError(t, sqliteDB.Exec(`
		INSERT INTO w_system_configs (key, value, type, visibility, description)
		VALUES ('openresty_custom_legacy', 'x', 'business', 0, 'legacy'), ('pingora_enabled', 'true', 'business', 0, 'legacy')
	`).Error)
	require.NoError(t, sqliteDB.Exec(`
		INSERT INTO of_config_versions (version, snapshot_json, main_config, rendered_config, checksum, is_active, engine, created_by)
		VALUES ('v3-openresty', '{}', '', '', 'sum-old', 0, 'openresty', 'test'),
		       ('edge-live-r1', '{"routes":[]}', '', '', 'sum-new', 1, 'pingora', 'test')
	`).Error)

	var beforeRevision int64
	require.NoError(t, sqliteDB.Raw("SELECT source_revision FROM of_edge_snapshot_state WHERE id = 1").Scan(&beforeRevision).Error)

	_, err = provider.UpTo(ctx, 202612100004)
	require.NoError(t, err)

	var node fixtures.OpenFlareNode
	require.NoError(t, sqliteDB.Where("node_id = ?", "edge-keep").Take(&node).Error)
	assert.Equal(t, "healthy", node.EdgeStatus)
	assert.Equal(t, "serving", node.EdgeMessage)
	assert.EqualValues(t, 42, node.EdgeConnections)
	assert.True(t, node.RestartEdgeRequested)

	var retiredConfigs int64
	require.NoError(t, sqliteDB.Raw("SELECT COUNT(*) FROM w_system_configs WHERE key LIKE 'openresty_%' OR key = 'pingora_enabled'").Scan(&retiredConfigs).Error)
	assert.Zero(t, retiredConfigs)

	var openrestyVersions int64
	require.NoError(t, sqliteDB.Raw("SELECT COUNT(*) FROM of_config_versions WHERE engine = 'openresty'").Scan(&openrestyVersions).Error)
	assert.Zero(t, openrestyVersions)

	var pingoraVersions int64
	require.NoError(t, sqliteDB.Raw("SELECT COUNT(*) FROM of_config_versions WHERE version = 'edge-live-r1'").Scan(&pingoraVersions).Error)
	assert.Equal(t, int64(1), pingoraVersions)

	var afterRevision int64
	require.NoError(t, sqliteDB.Raw("SELECT source_revision FROM of_edge_snapshot_state WHERE id = 1").Scan(&afterRevision).Error)
	assert.Equal(t, beforeRevision+1, afterRevision)
}

func TestWAFBlockPageMigrationsAndTriggers(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	sqlDB, err := sqliteDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	gooseFS, err := fs.Sub(migrationFS, "goose/sqlite")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, gooseFS)
	require.NoError(t, err)

	ctx := context.Background()
	_, err = provider.UpTo(ctx, 202701020001)
	require.NoError(t, err)

	var beforeRevision int64
	require.NoError(t, sqliteDB.Raw("SELECT source_revision FROM of_edge_snapshot_state WHERE id = 1").Scan(&beforeRevision).Error)

	_, err = provider.UpTo(ctx, 202701020003)
	require.NoError(t, err)

	var seedRows []model.SystemConfig
	require.NoError(t, sqliteDB.Where("key IN ?", []string{model.ConfigKeyWAFBlockPageEnabled, model.ConfigKeyWAFBlockPageHTML}).Order("key ASC").Find(&seedRows).Error)
	require.Len(t, seedRows, 2)
	assert.Equal(t, model.ConfigKeyWAFBlockPageEnabled, seedRows[0].Key)
	assert.Equal(t, "true", seedRows[0].Value)
	assert.Equal(t, model.ConfigKeyWAFBlockPageHTML, seedRows[1].Key)
	assert.Equal(t, "", seedRows[1].Value)

	var afterSeed int64
	require.NoError(t, sqliteDB.Raw("SELECT source_revision FROM of_edge_snapshot_state WHERE id = 1").Scan(&afterSeed).Error)
	assert.Equal(t, beforeRevision+2, afterSeed)

	require.NoError(t, sqliteDB.Exec("UPDATE w_system_configs SET value = 'false' WHERE key = ?", model.ConfigKeyWAFBlockPageEnabled).Error)
	var afterUpdate int64
	require.NoError(t, sqliteDB.Raw("SELECT source_revision FROM of_edge_snapshot_state WHERE id = 1").Scan(&afterUpdate).Error)
	assert.Equal(t, afterSeed+1, afterUpdate)

	_, err = provider.DownTo(ctx, 202701020001)
	require.NoError(t, err)
	var remaining int64
	require.NoError(t, sqliteDB.Raw("SELECT COUNT(*) FROM w_system_configs WHERE key IN (?, ?)", model.ConfigKeyWAFBlockPageEnabled, model.ConfigKeyWAFBlockPageHTML).Scan(&remaining).Error)
	assert.Zero(t, remaining)
}

func openPostgresUpgradeSchema(t *testing.T) (*gorm.DB, *goose.Provider) {
	t.Helper()
	dsn := os.Getenv("OPENFLARE_TEST_POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("TEST_POSTGRES_DSN")
	}
	if dsn == "" {
		t.Skip("set OPENFLARE_TEST_POSTGRES_DSN to a disposable PostgreSQL database")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	sqlDB.SetMaxOpenConns(1)
	schema := fmt.Sprintf("openflare_upgrade_%d", time.Now().UnixNano())
	require.NoError(t, database.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { require.NoError(t, database.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	require.NoError(t, database.Exec("SET search_path TO "+schema).Error)
	dir, err := fs.Sub(migrationFS, "goose/postgres")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, dir, goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	return database, provider
}

func TestPostgresBuiltinIPGroupUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		version, nextID, firstSeed int64
		key                        string
	}{
		{"imported", 202612120022, 40, 41, "high_risk"},
		{"ahead", 202612120022, 900, 900, "high_risk"},
		{"resume_after_risk_group", 202612120041, 1, 41, "cloudflare_cdn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, provider := openPostgresUpgradeSchema(t)
			_, err := provider.UpTo(t.Context(), tc.version)
			require.NoError(t, err)
			require.NoError(t, db.Exec("INSERT INTO of_waf_ip_groups(id,name,type) VALUES (2,'Cloudflare CDN','manual'), (40,'High-risk IP','manual')").Error)
			require.NoError(t, db.Exec("SELECT setval(pg_get_serial_sequence('of_waf_ip_groups','id'), ?, false)", tc.nextID).Error)

			report, err := runRelationalMigrations(db, "PostgreSQL", dialectPostgres, "goose/postgres")
			require.NoError(t, err)
			require.True(t, report.Applied)
			var seeded, total int64
			require.NoError(t, db.Raw("SELECT id FROM of_waf_ip_groups WHERE builtin_key = ?", tc.key).Row().Scan(&seeded))
			require.Equal(t, tc.firstSeed, seeded)
			require.NoError(t, db.Raw("SELECT COUNT(*) FROM of_waf_ip_groups WHERE builtin_key <> ''").Row().Scan(&total))
			require.EqualValues(t, 13, total)
			var ids []int64
			require.NoError(t, db.Table("of_waf_ip_groups").Where("builtin_key = ''").Order("id").Pluck("id", &ids).Error)
			require.Equal(t, []int64{2, 40}, ids)
			report, err = runRelationalMigrations(db, "PostgreSQL", dialectPostgres, "goose/postgres")
			require.NoError(t, err)
			require.False(t, report.Applied)
		})
	}
}

func TestAccessLogUint32WideningPreservesPostgresRows(t *testing.T) {
	ctx := t.Context()
	database, provider := openPostgresUpgradeSchema(t)
	_, err := provider.UpTo(ctx, 202612100004)
	require.NoError(t, err)
	require.NoError(t, database.Exec("INSERT INTO of_node_access_logs (id, logged_at, request_time_ms, tcp_rtt_us) VALUES (1, now(), 42, 13)").Error)
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, database.Exec("INSERT INTO of_node_access_logs (id, logged_at, request_time_ms, tcp_rtt_us) VALUES (2, now(), 4294967295, 4294967295)").Error)
	var rtts, durations []uint32
	require.NoError(t, database.Table("of_node_access_logs").Order("id").Pluck("tcp_rtt_us", &rtts).Error)
	require.NoError(t, database.Table("of_node_access_logs").Order("id").Pluck("request_time_ms", &durations).Error)
	require.Equal(t, []uint32{13, 4_294_967_295}, rtts)
	require.Equal(t, []uint32{42, 4_294_967_295}, durations)
}

func TestSQLiteLogTimeMigrationPreservesOffsetsAndPrecision(t *testing.T) {
	g, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := g.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	dir, err := fs.Sub(migrationFS, "goose/sqlite")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, dir, goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = provider.UpTo(t.Context(), 202612110100)
	require.NoError(t, err)
	require.NoError(t, g.Exec("INSERT INTO of_node_access_logs(id,node_id,logged_at) VALUES(1,'edge','2026-12-12 05:44:59.999999999+05:45')").Error)
	require.NoError(t, g.Exec("INSERT INTO w_user_access_logs(id,created_at) VALUES(2,'2026-12-11T19:00:00-05:00')").Error)
	require.NoError(t, g.Exec("INSERT INTO of_node_metric_snapshots(id,node_id,captured_at) VALUES(3,'edge','2026-12-12 05:45:00+05:45')").Error)
	_, err = runRelationalMigrations(g, "SQLite", dialectSqlite, "goose/sqlite")
	require.NoError(t, err)
	var edge, audit, metric string
	require.NoError(t, g.Raw("SELECT CAST(captured_at AS TEXT) FROM of_node_metric_snapshots").Row().Scan(&metric))
	require.Equal(t, "2026-12-12 00:00:00+00:00", metric)
	require.NoError(t, g.Raw("SELECT CAST(logged_at AS TEXT) FROM of_node_access_logs").Row().Scan(&edge))
	require.NoError(t, g.Raw("SELECT CAST(created_at AS TEXT) FROM w_user_access_logs").Row().Scan(&audit))
	require.Equal(t, "2026-12-11 23:59:59.999999999+00:00", edge)
	require.Equal(t, "2026-12-12 00:00:00+00:00", audit)
}

func TestExpandRequestDetailsMigrationPreservesRows(t *testing.T) {
	ctx := t.Context()
	g, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := g.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	dir, err := fs.Sub(migrationFS, "goose/sqlite")
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, dir, goose.WithDisableGlobalRegistry(true))
	require.NoError(t, err)
	_, err = provider.UpTo(ctx, 202612140005)
	require.NoError(t, err)

	reqID := strings.Repeat("a", 32)
	checksum := strings.Repeat("b", 64)
	require.NoError(t, g.Exec(`INSERT INTO of_request_details (access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json) VALUES (1, '2026-12-14 00:00:00+00:00', ?, 'edge-1', 2, 3, ?, 9999999999999999, '{"old":1}')`, reqID, checksum).Error)

	_, err = provider.Up(ctx)
	require.NoError(t, err)

	var kept string
	require.NoError(t, g.Raw("SELECT detail_json FROM of_request_details WHERE access_log_id = 1").Scan(&kept).Error)
	require.Equal(t, `{"old":1}`, kept)

	large := strings.Repeat("x", 131072)
	require.NoError(t, g.Exec(`INSERT INTO of_request_details (access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json) VALUES (2, '2026-12-14 00:00:00+00:00', ?, 'edge-1', 2, 3, ?, 9999999999999999, ?)`, reqID, checksum, large).Error)
	require.Error(t, g.Exec(`INSERT INTO of_request_details (access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json) VALUES (3, '2026-12-14 00:00:00+00:00', ?, 'edge-1', 2, 3, ?, 9999999999999999, ?)`, reqID, checksum, large+"y").Error)

	_, err = provider.DownTo(ctx, 202612140005)
	require.NoError(t, err)
	_, err = provider.Up(ctx)
	require.NoError(t, err)
}
