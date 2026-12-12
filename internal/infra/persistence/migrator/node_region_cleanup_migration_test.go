// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestNodeRegionCleanupMigrations(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		testNodeRegionCleanupMigrations(t, sqlite.Open(filepath.Join(t.TempDir(), "cleanup.db")), dialectSqlite, "goose/sqlite")
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("OPENFLARE_TEST_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("OPENFLARE_TEST_POSTGRES_DSN is not set")
		}
		testNodeRegionCleanupMigrations(t, postgres.Open(dsn), dialectPostgres, "goose/postgres")
	})
}

func testNodeRegionCleanupMigrations(t *testing.T, dialector gorm.Dialector, dialect, directory string) {
	t.Helper()
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	if dialect == dialectPostgres {
		schema := fmt.Sprintf("node_region_cleanup_%d", time.Now().UnixNano())
		require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
		require.NoError(t, db.Exec("SET search_path TO "+schema).Error)
	}

	goose.SetBaseFS(migrationFS)
	require.NoError(t, goose.SetDialect(dialect))

	// 1) Simulate Canary-era schema (before 202612020002 region tags & owner scope).
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020001))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "network_group"))

	require.NoError(t, db.Exec(`INSERT INTO of_nodes (node_id, name, access_token, network_group) VALUES ('canary-edge', 'Canary Edge', 'tok-canary', 'cn2-gia')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_node_tags (name, slug, color, description, default_weight) VALUES ('Legacy User Tag', 'legacy-custom', 'blue', 'old', 1.4)`).Error)
	var legacyTagID uint
	require.NoError(t, db.Raw(`SELECT id FROM of_node_tags WHERE slug = 'legacy-custom'`).Scan(&legacyTagID).Error)
	require.NotZero(t, legacyTagID)
	require.NoError(t, db.Exec(`INSERT INTO of_node_tag_bindings (node_id, tag_id) VALUES ('canary-edge', ?)`, legacyTagID).Error)

	// Legacy OFC policy with adaptive_topology + fill_groups + backbone_links + http_groups.
	require.NoError(t, db.Exec(`UPDATE w_system_configs SET value = ? WHERE key = 'ofc_policy'`,
		`{"adaptive_topology":true,"fill_groups":[{"network_group":"cn2-gia","owners":["canary-edge"]}],"backbone_links":[{"left":{"node_id":"a","network_group":"g1"},"right":{"node_id":"b","network_group":"g2"}}],"http_groups":["g1"]}`).Error)

	// Legacy SmartDNS preset and visual flow policies containing filters.network_groups.
	presetCfg := `{"mode":"smart","weights":{"latency":0.55,"load":0.3,"geo":0.15},"use_tag_weights":true,"filters":{"node_ids":["canary-edge"],"countries":["CN"],"tags":["tag:1"],"network_groups":["cn2-gia"]}}`
	presetJDM := `{"nodes":[{"id":"input","name":"Request","type":"inputNode"},{"id":"expr-default","name":"Preset","type":"expressionNode","content":{"expressions":[{"id":"mode","key":"mode","value":"\"smart\""},{"id":"f_countries","key":"filters.countries","value":"[\"CN\"]"},{"id":"f_groups","key":"filters.network_groups","value":"[\"cn2-gia\"]"}]}},{"id":"output","name":"Decision","type":"outputNode"}],"edges":[{"id":"e-in","sourceId":"input","targetId":"expr-default"},{"id":"e-out","sourceId":"expr-default","targetId":"output"}]}`
	require.NoError(t, db.Exec(`INSERT INTO of_dns_policies (name, scope_type, strategy_type, config_json, jdm_json) VALUES ('Canary Preset', 'all', 'smart', ?, ?)`, presetCfg, presetJDM).Error)

	flowCfg := `{"mode":"smart","weights":{"latency":0.55,"load":0.3,"geo":0.15},"use_tag_weights":true,"filters":{"node_ids":[],"countries":[],"tags":[],"network_groups":[]},"graph":{"nodes":[{"id":"input","type":"input","label":"Query","position":{"x":0,"y":0},"data":{}},{"id":"act-1","type":"action","label":"Act","position":{"x":10,"y":10},"data":{"mode":"smart","filters":{"node_ids":[],"countries":["JP"],"tags":["tag:2"],"network_groups":["bgp"]}}},{"id":"output","type":"output","label":"Out","position":{"x":20,"y":20},"data":{}}],"edges":[{"id":"e1","source":"input","target":"act-1"},{"id":"e2","source":"act-1","target":"output"}]}}`
	flowJDM := `{"nodes":[{"id":"input","name":"Request","type":"inputNode"},{"id":"act-1","name":"Act","type":"expressionNode","content":{"expressions":[{"id":"f_countries","key":"filters.countries","value":"[\"JP\"]"},{"id":"f_groups","key":"filters.network_groups","value":"[\"bgp\"]"}]}},{"id":"output","name":"Decision","type":"outputNode"}],"edges":[{"id":"e1","sourceId":"input","targetId":"act-1"},{"id":"e2","sourceId":"act-1","targetId":"output"}]}`
	require.NoError(t, db.Exec(`INSERT INTO of_dns_policies (name, scope_type, strategy_type, config_json, jdm_json) VALUES ('Canary Flow', 'all', 'custom', ?, ?)`, flowCfg, flowJDM).Error)

	// 2) Upgrade through 202612020011 (owner assignment & new region tags), then create new owner-scoped tags & bindings.
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020011))
	var adminID uint64
	require.NoError(t, db.Raw(`SELECT id FROM w_users WHERE username = 'admin'`).Scan(&adminID).Error)
	require.NotZero(t, adminID)

	require.NoError(t, db.Exec(`INSERT INTO of_node_tags (owner_user_id, kind, name, slug, color, default_weight) VALUES (?, 'ordinary', 'Owner Premium', 'owner-premium', 'emerald', 1.3)`, adminID).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_node_tags (owner_user_id, kind, name, slug, color, default_weight) VALUES (?, 'region', 'Tokyo', 'tokyo', 'blue', 1.0)`, adminID).Error)
	var ownerOrdTagID, ownerRegionTagID uint
	require.NoError(t, db.Raw(`SELECT id FROM of_node_tags WHERE owner_user_id = ? AND slug = 'owner-premium'`, adminID).Scan(&ownerOrdTagID).Error)
	require.NoError(t, db.Raw(`SELECT id FROM of_node_tags WHERE owner_user_id = ? AND slug = 'tokyo'`, adminID).Scan(&ownerRegionTagID).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_node_tag_bindings (node_id, tag_id) VALUES ('canary-edge', ?), ('canary-edge', ?)`, ownerOrdTagID, ownerRegionTagID).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_compute_targets (project_id, region_id, deployment_id, revision) VALUES (1, ?, 1, 1)`, ownerRegionTagID).Error)

	// 3) Apply the tag and group cleanup before testing its rollback.
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020041))

	// Legacy unowned ordinary tags and their bindings are deleted; owner-scoped tags, bindings, and targets remain.
	var legacyRemaining int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM of_node_tags WHERE owner_user_id = 0 AND kind = 'ordinary'`).Scan(&legacyRemaining).Error)
	require.Zero(t, legacyRemaining)
	var legacyBindingRemaining int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM of_node_tag_bindings WHERE tag_id = ?`, legacyTagID).Scan(&legacyBindingRemaining).Error)
	require.Zero(t, legacyBindingRemaining)

	var preservedTagCount int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM of_node_tags WHERE owner_user_id = ?`, adminID).Scan(&preservedTagCount).Error)
	require.EqualValues(t, 2, preservedTagCount)
	var preservedBindingCount int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM of_node_tag_bindings WHERE node_id = 'canary-edge'`).Scan(&preservedBindingCount).Error)
	require.EqualValues(t, 2, preservedBindingCount)
	var preservedTargetCount int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM of_compute_targets WHERE region_id = ?`, ownerRegionTagID).Scan(&preservedTargetCount).Error)
	require.EqualValues(t, 1, preservedTargetCount)

	// OFC policy retains adaptive_topology and drops fill_groups/backbone_links/http_groups.
	var ofcRaw string
	require.NoError(t, db.Raw(`SELECT value FROM w_system_configs WHERE key = 'ofc_policy'`).Scan(&ofcRaw).Error)
	require.JSONEq(t, `{"adaptive_topology":true}`, ofcRaw)

	// DNS policies strip network_groups while preserving all remaining rules and filters.
	var gotPresetCfg, gotPresetJDM string
	require.NoError(t, db.Raw(`SELECT config_json FROM of_dns_policies WHERE name = 'Canary Preset'`).Scan(&gotPresetCfg).Error)
	require.NoError(t, db.Raw(`SELECT jdm_json FROM of_dns_policies WHERE name = 'Canary Preset'`).Scan(&gotPresetJDM).Error)
	require.NotContains(t, gotPresetCfg, "network_groups")
	require.NotContains(t, gotPresetJDM, "filters.network_groups")
	var parsedPreset map[string]any
	require.NoError(t, json.Unmarshal([]byte(gotPresetCfg), &parsedPreset))
	filters := parsedPreset["filters"].(map[string]any)
	require.Equal(t, []any{"CN"}, filters["countries"])
	require.Equal(t, []any{"tag:1"}, filters["tags"])
	require.Equal(t, []any{"canary-edge"}, filters["node_ids"])
	require.Contains(t, gotPresetJDM, "filters.countries")

	var gotFlowCfg, gotFlowJDM string
	require.NoError(t, db.Raw(`SELECT config_json FROM of_dns_policies WHERE name = 'Canary Flow'`).Scan(&gotFlowCfg).Error)
	require.NoError(t, db.Raw(`SELECT jdm_json FROM of_dns_policies WHERE name = 'Canary Flow'`).Scan(&gotFlowJDM).Error)
	require.NotContains(t, gotFlowCfg, "network_groups")
	require.NotContains(t, gotFlowJDM, "filters.network_groups")
	require.Contains(t, gotFlowCfg, `"JP"`)
	require.Contains(t, gotFlowCfg, `"tag:2"`)
	require.Contains(t, gotFlowJDM, "filters.countries")

	// of_nodes.network_group column and old index are dropped; new owner index exists; rollback & re-up work.
	require.False(t, db.Migrator().HasColumn("of_nodes", "network_group"))
	require.False(t, db.Migrator().HasIndex("of_nodes", "idx_of_nodes_ofc_group"))
	require.True(t, db.Migrator().HasIndex("of_nodes", "idx_of_nodes_ofc_owner"))

	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020040))
	require.True(t, db.Migrator().HasColumn("of_nodes", "network_group"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020041))
	require.False(t, db.Migrator().HasColumn("of_nodes", "network_group"))
}
