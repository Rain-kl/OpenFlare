// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupWAFTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&fixtures.OpenFlareWAFRuleGroup{},
		&fixtures.OpenFlareWAFIPGroup{},
		&fixtures.OpenFlareWAFRuleGroupBinding{},
		&fixtures.OpenFlareAttackGroup{},
		&fixtures.OpenFlareWAFWhitelistEntry{},
		&fixtures.ProxyRoute{},
	))

	db.SetDB(sqliteDB)
	return func() {
		db.SetDB(nil)
	}
}

func TestPruneIPGroupExtIPs(t *testing.T) {
	group := &cpsecurity.WAFIPGroup{
		ExtIPs: `[{"ip":"203.0.113.10","captured_at":"2026-06-18T10:00:00Z"},{"ip":"203.0.113.11","captured_at":"2026-06-18T11:00:00Z"}]`,
	}
	err := pruneIPGroupExtIPs(group, []string{"203.0.113.10"})
	require.NoError(t, err)
	assert.JSONEq(t, `[{"ip":"203.0.113.10","captured_at":"2026-06-18T10:00:00Z"}]`, group.ExtIPs)
}

func TestUpdateIPGroupPrunesAutomaticExtIPs(t *testing.T) {
	cleanup := setupWAFTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateIPGroup(ctx, IPGroupInput{
		Name:       "auto group",
		Type:       wafIPGroupTypeAutomatic,
		Enabled:    true,
		AutoConfig: []byte(`{"lookback":"60m","ttl":-1,"rules":[{"name":"scan","expr":"request_count > 1"}]}`),
	})
	require.NoError(t, err)

	group, err := cpsecurity.GetWAFIPGroupByID(ctx, created.ID)
	require.NoError(t, err)
	group.IPList = `["203.0.113.10","203.0.113.11"]`
	group.ExtIPs = `[{"ip":"203.0.113.10","captured_at":"2026-06-18T10:00:00Z"},{"ip":"203.0.113.11","captured_at":"2026-06-18T11:00:00Z"}]`
	require.NoError(t, cpsecurity.UpdateWAFIPGroup(ctx, group))

	updated, err := UpdateIPGroup(ctx, created.ID, IPGroupInput{
		Name:       created.Name,
		Type:       created.Type,
		Enabled:    created.Enabled,
		IPList:     []string{"203.0.113.10"},
		AutoConfig: created.AutoConfig,
	})
	require.NoError(t, err)
	require.Len(t, updated.IPList, 1)
	assert.Equal(t, "203.0.113.10", updated.IPList[0])
	require.Len(t, updated.ExtIPs, 1)
	assert.Equal(t, "203.0.113.10", updated.ExtIPs[0].IP)
}

func TestIPGroupViewAndSnapshotMembers(t *testing.T) {
	t.Cleanup(setupWAFTestDB(t))
	ctx := t.Context()
	group := &cpsecurity.WAFIPGroup{
		Name: "members", Type: "manual", Enabled: true,
		IPList: `["2001:db8::2","192.0.2.1", "2001:db8::\u0032"]`,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, group))
	ids := map[uint]struct{}{group.ID: {}}
	want := []string{"2001:db8::2", "192.0.2.1", "2001:db8::2"}
	view, err := buildIPGroupView(group, 0)
	require.NoError(t, err)
	require.Equal(t, want, view.IPList)
	groups, err := buildSnapshotWAFIPGroups(ctx, ids)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, want, groups[0].IPList)

	group.IPList = `["192.0.2.1","192.0.2.2",3]`
	require.NoError(t, cpsecurity.UpdateWAFIPGroup(ctx, group))
	_, err = buildIPGroupView(group, 0)
	require.ErrorAs(t, err, new(*json.UnmarshalTypeError))
	groups, err = buildSnapshotWAFIPGroups(ctx, ids)
	require.EqualError(t, err, "ip_list payload is invalid")
	require.Nil(t, groups)
}

func TestIPGroupCountriesOptIn(t *testing.T) {
	t.Cleanup(setupWAFTestDB(t))
	ctx := t.Context()
	group := &cpsecurity.WAFIPGroup{Name: "country opt-in", Type: "manual", Enabled: true, IPList: `["8.8.8.8","10.0.0.1"]`}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, group))
	unexpanded, err := GetIPGroup(ctx, group.ID)
	require.NoError(t, err)
	require.Nil(t, unexpanded.MemberCountries)
	expanded, err := getIPGroup(ctx, group.ID, true)
	require.NoError(t, err)
	require.NotNil(t, expanded.MemberCountries)
	require.NotEmpty(t, (*expanded.MemberCountries)["8.8.8.8"])
	require.NotContains(t, *expanded.MemberCountries, "10.0.0.1")
	require.Equal(t, unexpanded.IPList, expanded.IPList)
}

func TestSnapshotBatchReadsReferencedIPGroups(t *testing.T) {
	t.Cleanup(setupWAFTestDB(t))
	ctx := context.Background()
	conn := db.DB(ctx)
	for _, id := range []uint{7, 8} {
		require.NoError(t, conn.Create(&fixtures.OpenFlareWAFIPGroup{ID: id, Name: fmt.Sprintf("group-%d", id), Type: "manual", IPList: `["192.0.2.1"]`}).Error)
	}
	graph := RuleGraph{SchemaVersion: RuleGraphSchemaVersion,
		Nodes: []RuleNode{
			{ID: "start", Type: RuleNodeStart, Config: rawConfig(`{}`)},
			{ID: "match", Type: RuleNodeIPMatch, Config: rawConfig(`{"ip_group_ids":[8,7,8]}`)},
			{ID: "allow", Type: RuleNodeAllow, Config: rawConfig(`{}`)},
		},
		Edges: []RuleEdge{
			{ID: "a", Source: "start", SourceHandle: "next", Target: "match"},
			{ID: "b", Source: "match", SourceHandle: "true", Target: "allow"},
			{ID: "c", Source: "match", SourceHandle: "false", Target: "allow"},
		},
	}
	raw, err := json.Marshal(graph)
	require.NoError(t, err)
	for _, name := range []string{"one", "two"} {
		require.NoError(t, conn.Create(&fixtures.OpenFlareWAFRuleGroup{Name: name, Graph: string(raw), Enabled: true}).Error)
	}
	reads := 0
	require.NoError(t, conn.Callback().Query().After("gorm:query").Register("test:count_waf_group_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == (fixtures.OpenFlareWAFIPGroup{}).TableName() {
			reads++
		}
	}))
	snapshot, err := CompileSiteSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Len(t, snapshot.RuleGroups, 2)
	require.Len(t, snapshot.IPGroups, 2)
	assert.Equal(t, uint(7), snapshot.IPGroups[0].ID)
	assert.Equal(t, uint(8), snapshot.IPGroups[1].ID)
	assert.Equal(t, 1, reads, "repeated references across enabled graphs must share a read")

	require.NoError(t, conn.Delete(&fixtures.OpenFlareWAFIPGroup{}, 8).Error)
	reads = 0
	snapshot, err = CompileSiteSnapshot(ctx, nil)
	require.ErrorContains(t, err, "IP group 8 was not found")
	assert.Empty(t, snapshot.RuleGroups, "never publish a partially resolved graph")
	assert.Equal(t, 1, reads)
}

func TestSnapshotIPGroupsFollowReferenceOrderAndRejectMissingGroups(t *testing.T) {
	t.Cleanup(setupWAFTestDB(t))
	ctx := t.Context()
	first := &cpsecurity.WAFIPGroup{Name: "first", Type: "manual", Enabled: true, IPList: `["192.0.2.1"]`}
	second := &cpsecurity.WAFIPGroup{Name: "second", Type: "manual", Enabled: true, IPList: `["192.0.2.2"]`}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, first))
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, second))

	// References arrive unordered; the snapshot follows group ID order so the
	// published document stays byte-stable across map iteration.
	groups, err := buildSnapshotWAFIPGroups(ctx, map[uint]struct{}{second.ID: {}, first.ID: {}})
	require.NoError(t, err)
	require.Len(t, groups, 2)
	require.Equal(t, first.ID, groups[0].ID)
	require.Equal(t, second.ID, groups[1].ID)

	missing := second.ID + 100
	_, err = buildSnapshotWAFIPGroups(ctx, map[uint]struct{}{first.ID: {}, missing: {}})
	require.EqualError(t, err, fmt.Sprintf("IP group %d was not found", missing))
}
