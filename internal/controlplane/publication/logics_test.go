// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication/internal/store"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/pkg/cache/ram"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupConfigVersionTestDB(t *testing.T) func() {
	t.Helper()

	// 同 origin_error_page_snapshot_test.go：换 DB 前后重置进程级 RAM 配置缓存。
	ram.ResetForTest()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&fixtures.ProxyRoute{},
		&fixtures.OpenFlareSitePerformancePolicy{},
		&fixtures.OpenFlarePoWPolicy{},
		&fixtures.Zone{},
		&fixtures.ZoneDomain{},
		&store.ConfigVersionRow{},
		&store.SnapshotState{},
		&fixtures.OpenFlareWAFRuleGroup{},
		&fixtures.OpenFlareAttackGroup{},
		&fixtures.OpenFlareWAFWhitelistEntry{},
		&fixtures.OpenFlareWAFRuleGroupBinding{},
		&fixtures.OpenFlareWAFIPGroup{},
		&model.SystemConfig{},
	))

	require.NoError(t, sqliteDB.Create(&store.SnapshotState{ID: 1, SourceRevision: 1}).Error)
	db.SetDB(sqliteDB)
	return func() {
		db.SetDB(nil)
		ram.ResetForTest()
	}
}

func createSnapshotZoneDomains(t *testing.T, ctx context.Context, route *cpsite.ProxyRoute, domains ...string) {
	t.Helper()
	zone := &fixtures.Zone{Domain: fmt.Sprintf("zone-%d.example", route.ID)}
	require.NoError(t, db.DB(ctx).Create(zone).Error)
	for _, domain := range domains {
		require.NoError(t, db.DB(ctx).Create(&fixtures.ZoneDomain{
			ZoneID:       zone.ID,
			ProxyRouteID: &route.ID,
			Domain:       domain,
		}).Error)
	}
}

func TestBuildCurrentConfigBundleWithoutAssets(t *testing.T) {
	t.Cleanup(setupConfigVersionTestDB(t))
	ctx := t.Context()
	require.NoError(t, db.DB(ctx).Create(&model.SystemConfig{
		Key: model.ConfigKeyOriginErrorPageEnabled, Value: "false", Type: "business",
	}).Error)
	require.NoError(t, db.DB(ctx).Create(&model.SystemConfig{
		Key: model.ConfigKeyWAFBlockPageEnabled, Value: "false", Type: "business",
	}).Error)
	bundle, err := buildCurrentConfigBundle(ctx)
	require.NoError(t, err)
	assert.Equal(t, "[]", bundle.SupportFilesJSON)
}

func TestBuildSnapshotWAFDocumentUsesNormalizedSiteNames(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	route := &cpsite.ProxyRoute{
		SiteName:  "example.com",
		OriginURL: "http://origin.example.com:8080",
		Upstreams: `["http://origin.example.com:8080"]`,
		Enabled:   true,
	}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	createSnapshotZoneDomains(t, ctx, route, "example.com", "www.example.com")

	require.NoError(t, waf.EnsureDefaultRuleGroup(ctx))
	globalGroup, err := cpsecurity.GetGlobalWAFRuleGroup(ctx)
	require.NoError(t, err)

	customGroup := createSnapshotRule(t, ctx, "pow-group", waf.DefaultRuleGraph())
	require.NoError(t, cpsecurity.ReplaceWAFRuleGroupBindings(ctx, customGroup.ID, []uint{route.ID}))

	bundle, err := buildCurrentConfigBundle(ctx)
	require.NoError(t, err)
	var document edgeconfig.Document
	require.NoError(t, json.Unmarshal([]byte(bundle.SnapshotJSON), &document))
	require.Len(t, document.Routes, 1)
	assert.Equal(t, "example.com", document.Routes[0].SiteName)
	wafRuntime := document.WAF
	require.NotEmpty(t, wafRuntime.RuleGroups)
	assert.Equal(t, globalGroup.ID, wafRuntime.RuleGroups[0].ID)
	assert.True(t, wafRuntime.RuleGroups[0].IsGlobal)
	require.Len(t, wafRuntime.Bindings, 1)
	assert.Equal(t, route.ID, wafRuntime.Bindings[0].RouteID)
	assert.Equal(t, "example.com", wafRuntime.Bindings[0].SiteName)
	assert.Equal(t, []uint{customGroup.ID}, wafRuntime.Bindings[0].RuleGroupIDs)
	assert.Contains(t, bundle.SnapshotJSON, `"site_name":"example.com"`)
}

func TestBuildCurrentConfigBundleEnablesGlobalPoWWithoutExplicitBinding(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	route := &cpsite.ProxyRoute{
		SiteName:  "pow-global.example.com",
		OriginURL: "http://origin.example.com:8080",
		Upstreams: `["http://origin.example.com:8080"]`,
		Enabled:   true,
	}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	createSnapshotZoneDomains(t, ctx, route, "pow-global.example.com")

	require.NoError(t, waf.EnsureDefaultRuleGroup(ctx))
	globalGroup, err := cpsecurity.GetGlobalWAFRuleGroup(ctx)
	require.NoError(t, err)
	graphJSON, err := json.Marshal(snapshotPoWGraph())
	require.NoError(t, err)
	_, err = cpsecurity.UpdateWAFRuleGraph(ctx, globalGroup.ID, globalGroup.Revision, string(graphJSON))
	require.NoError(t, err)

	bundle, err := buildCurrentConfigBundle(ctx)
	require.NoError(t, err)
	var document edgeconfig.Document
	require.NoError(t, json.Unmarshal([]byte(bundle.SnapshotJSON), &document))
	wafRuntime := document.WAF
	require.NotEmpty(t, wafRuntime.RuleGroups)
	assert.Equal(t, globalGroup.ID, wafRuntime.RuleGroups[0].ID)
	assert.True(t, wafRuntime.RuleGroups[0].IsGlobal)
	assert.Equal(t, string(waf.RuleNodePoW), wafRuntime.RuleGroups[0].Graph.Nodes["pow"].Type)
	require.Len(t, wafRuntime.Bindings, 1)
	assert.Equal(t, "pow-global.example.com", wafRuntime.Bindings[0].SiteName)
	assert.Empty(t, wafRuntime.Bindings[0].RuleGroupIDs)
}
