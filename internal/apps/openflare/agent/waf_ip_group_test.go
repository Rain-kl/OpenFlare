// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupWAFIPGroupTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&fixtures.OpenFlareWAFIPGroup{},
		&fixtures.ConfigVersion{},
	))

	db.SetDB(sqliteDB)
	lastIPGroupEncoding.Store(nil)
	return func() {
		db.SetDB(nil)
		lastIPGroupEncoding.Store(nil)
	}
}

func decodeIPGroupResource(t *testing.T, resource configResource) protocol.WAFIPGroup {
	t.Helper()
	require.NotEmpty(t, resource.InlineJSON)
	var group protocol.WAFIPGroup
	require.NoError(t, json.Unmarshal([]byte(resource.InlineJSON), &group))
	return group
}

func seedActiveConfigWithWAFIPGroup(t *testing.T, ctx context.Context, ipGroupID uint) {
	t.Helper()

	snapshot := map[string]any{
		"routes": []any{},
		"waf": map[string]any{
			"rule_groups": []map[string]any{
				{
					"id":                     1,
					"name":                   "agent refs",
					"enabled":                true,
					"ip_blacklist_group_ids": []uint{ipGroupID},
				},
			},
			"bindings": []any{},
		},
	}
	snapshotJSON, err := json.Marshal(snapshot)
	require.NoError(t, err)

	require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version:      "20260618-001",
		SnapshotJSON: string(snapshotJSON),
		Checksum:     "test-checksum",
		IsActive:     true,
	}).Error)
}

func seedActiveConfigWithWAFGraphIPGroup(t *testing.T, ctx context.Context, ipGroupID uint) {
	t.Helper()

	snapshot := map[string]any{
		"routes": []any{},
		"waf": map[string]any{
			"rule_groups": []map[string]any{
				{
					"id":      1,
					"name":    "graph refs",
					"enabled": true,
					"graph": map[string]any{
						"entry": "start",
						"nodes": map[string]any{
							"start": map[string]any{
								"type":   "start",
								"config": map[string]any{},
								"next":   map[string]string{"next": "match"},
							},
							"match": map[string]any{
								"type": "ip_match",
								"config": map[string]any{
									"ip_group_ids": []uint{ipGroupID, 0, ipGroupID},
								},
								"next": map[string]string{"true": "allow", "false": "allow"},
							},
							"allow": map[string]any{
								"type":   "allow",
								"config": map[string]any{},
							},
						},
					},
				},
			},
			"bindings": []any{},
		},
	}
	snapshotJSON, err := json.Marshal(snapshot)
	require.NoError(t, err)

	require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version:      "20260713-graph-001",
		SnapshotJSON: string(snapshotJSON),
		Checksum:     "graph-test-checksum",
		IsActive:     true,
	}).Error)
}

func TestIPGroupResourcesDiscoverGraphReferences(t *testing.T) {
	cleanup := setupWAFIPGroupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	ipGroup := &cpsecurity.WAFIPGroup{
		Name:    "graph runtime group",
		Type:    "manual",
		Enabled: true,
		IPList:  `["192.0.2.88"]`,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, ipGroup))
	seedActiveConfigWithWAFGraphIPGroup(t, ctx, ipGroup.ID)

	resources, err := describeIPGroups(ctx, nil)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	group := decodeIPGroupResource(t, resources[ipGroupPrefix+strconv.FormatUint(uint64(ipGroup.ID), 10)])
	assert.Equal(t, ipGroup.ID, group.ID)
	assert.Equal(t, []string{"192.0.2.88"}, group.IPList)
}

func TestIPGroupResourcesRejectMalformedIPMatchConfig(t *testing.T) {
	cleanup := setupWAFIPGroupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version: "20260713-malformed-001",
		SnapshotJSON: `{"waf":{"rule_groups":[{"id":7,"graph":{"entry":"match","nodes":{` +
			`"match":{"type":"ip_match","config":{"ip_group_ids":"not-an-array"}}}}}],"bindings":[]}}`,
		Checksum: "malformed-test-checksum",
		IsActive: true, Engine: enginePingora,
	}).Error)

	_, err := describeIPGroups(ctx, nil)
	require.ErrorContains(t, err, "rule 7, node match")
	require.ErrorContains(t, err, "invalid IP match configuration")
}

func TestIPGroupResourcesRejectOversizedActiveSnapshot(t *testing.T) {
	cleanup := setupWAFIPGroupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	ipGroup := &cpsecurity.WAFIPGroup{
		Name:    strings.Repeat("x", protocol.MaxWAFIPGroupSnapshotBytes),
		Type:    "manual",
		Enabled: true,
		IPList:  `[]`,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, ipGroup))
	seedActiveConfigWithWAFGraphIPGroup(t, ctx, ipGroup.ID)

	resources, err := describeIPGroups(ctx, nil)
	require.Nil(t, resources)
	require.ErrorContains(t, err, "WAF IP group snapshot size")
	require.ErrorContains(t, err, "exceeds the limit")
}

func TestIPGroupResourcesTrackOnlyActiveRevisions(t *testing.T) {
	t.Cleanup(setupWAFIPGroupTestDB(t))
	ctx := context.Background()
	ipGroup := &cpsecurity.WAFIPGroup{
		Name: "agent runtime group", Type: "manual", Enabled: true, IPList: `["203.0.113.44"]`,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, ipGroup))
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, &cpsecurity.WAFIPGroup{
		Name: "unreferenced", Type: "manual", Enabled: true, IPList: `["192.0.2.17"]`,
	}))
	seedActiveConfigWithWAFIPGroup(t, ctx, ipGroup.ID)

	key := ipGroupPrefix + strconv.FormatUint(uint64(ipGroup.ID), 10)
	read := func(expectedIP string) protocol.ConfigResource {
		t.Helper()
		resources, err := describeIPGroups(ctx, nil)
		require.NoError(t, err)
		require.Len(t, resources, 1)
		resource := resources[key].ConfigResource
		require.NotEmpty(t, resource.Revision)
		require.Equal(t, resourceDigest(resource.InlineJSON), resource.SHA256)
		var group protocol.WAFIPGroup
		require.NoError(t, json.Unmarshal([]byte(resource.InlineJSON), &group))
		require.Equal(t, ipGroup.ID, group.ID)
		require.Equal(t, group.Checksum, resource.Revision)
		require.Equal(t, []string{expectedIP}, group.IPList)
		return resource
	}
	// Re-read the active identity but never fetch the full immutable release
	// again while editing the separately versioned group membership.
	before := read("203.0.113.44")
	queries := db.DB(ctx).Callback().Query()
	const callback = "test:count_full_releases"
	var fullReads int
	require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == (&fixtures.ConfigVersion{}).TableName() && len(tx.Statement.Selects) == 0 {
			fullReads++
		}
	}))
	require.Equal(t, before, read("203.0.113.44"))
	ipGroup.IPList = `["203.0.113.45"]`
	require.NoError(t, cpsecurity.UpdateWAFIPGroup(ctx, ipGroup))

	after := read("203.0.113.45")
	require.NotEqual(t, before.Revision, after.Revision)
	require.NotEqual(t, before.SHA256, after.SHA256)
	_, err := pullConfigResource(ctx, nil, key, before.SHA256)
	require.ErrorIs(t, err, errConfigResourceChanged)
	require.NoError(t, queries.Remove(callback))
	require.Zero(t, fullReads)
	require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version: "next-release", ReleaseSequence: 2, IsActive: true, SnapshotJSON: `{"routes":[]}`, Checksum: "empty",
	}).Error)
	resources, err := describeIPGroups(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, resources)
}

func TestIPGroupResourcesClearDisabledMembers(t *testing.T) {
	cleanup := setupWAFIPGroupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	ipGroup := &cpsecurity.WAFIPGroup{
		Name:    "disabled group",
		Type:    "manual",
		Enabled: true,
		IPList:  `["203.0.113.10"]`,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, ipGroup))
	ipGroup.Enabled = false
	require.NoError(t, cpsecurity.UpdateWAFIPGroup(ctx, ipGroup))
	seedActiveConfigWithWAFIPGroup(t, ctx, ipGroup.ID)

	resources, err := describeIPGroups(ctx, nil)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	group := decodeIPGroupResource(t, resources[ipGroupPrefix+strconv.FormatUint(uint64(ipGroup.ID), 10)])
	assert.False(t, group.Enabled)
	assert.Equal(t, []string{}, group.IPList)
	assert.NotEmpty(t, group.Checksum)
}

func TestIPGroupResourcesDoNotShareMutableEncodedBodies(t *testing.T) {
	t.Cleanup(setupWAFIPGroupTestDB(t))
	ctx := t.Context()

	ips := make([]string, 0, 4096)
	for i := range 4096 {
		ips = append(ips, fmt.Sprintf("198.51.%d.%d", i/256, i%256))
	}
	encoded, err := json.Marshal(ips)
	require.NoError(t, err)
	require.Greater(t, len(encoded), maxInlineConfigBytes)

	ipGroup := &cpsecurity.WAFIPGroup{Name: "shared body", Type: "manual", Enabled: true, IPList: string(encoded)}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, ipGroup))
	seedActiveConfigWithWAFIPGroup(t, ctx, ipGroup.ID)

	key := ipGroupPrefix + strconv.FormatUint(uint64(ipGroup.ID), 10)
	resources, err := describeIPGroups(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, resources[key].InlineJSON, "a large group must be pulled from the encoded body")
	expected := bytes.Clone(resources[key].body)
	require.NotEmpty(t, expected)

	// The cached encoding is shared with concurrent pulls, so a caller that
	// rewrites its copy must not corrupt later reads of the same resource.
	first, err := pullConfigResource(ctx, nil, key, resources[key].SHA256)
	require.NoError(t, err)
	require.Equal(t, expected, first)
	for i := range first {
		first[i] = 'x'
	}
	second, err := pullConfigResource(ctx, nil, key, resources[key].SHA256)
	require.NoError(t, err)
	require.Equal(t, expected, second)
}

func TestRetainIPGroupEncodingBoundsRetainedInputs(t *testing.T) {
	require.True(t, retainIPGroupEncoding(nil))
	require.True(t, retainIPGroupEncoding([]cpsecurity.RuntimeIPGroup{
		{ID: 1, Name: "small", Type: "manual", IPList: `["192.0.2.1"]`},
	}))

	// Only the retained source payload is bounded; a disabled group keeps a
	// member list that never reaches the runtime document.
	atLimit := strings.Repeat("x", protocol.MaxWAFIPGroupSnapshotBytes-len("manual")-len("edge"))
	require.True(t, retainIPGroupEncoding([]cpsecurity.RuntimeIPGroup{
		{ID: 1, Name: "edge", Type: "manual", IPList: atLimit},
	}))
	require.False(t, retainIPGroupEncoding([]cpsecurity.RuntimeIPGroup{
		{ID: 1, Name: "edge", Type: "manual", IPList: atLimit + "x"},
	}))
}
