// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package publication

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildSnapshotRejectsOversizedAggregateWAFIPGroups(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	// Each group remains below the existing 2 MiB per-subscription ceiling,
	// while the complete Agent runtime document exceeds the aggregate limit.
	ipList, err := json.Marshal(strings.Fields(strings.Repeat("192.0.2.1 ", 165000)))
	require.NoError(t, err)
	require.Less(t, len(ipList), 2<<20)

	groupIDs := make([]uint, 0, 12)
	for index := 0; index < 12; index++ {
		group := &model.OpenFlareWAFIPGroup{
			Name:    "aggregate-" + strings.Repeat("x", index),
			Type:    "manual",
			Enabled: true,
			IPList:  string(ipList),
		}
		require.NoError(t, db.DB(ctx).Create(group).Error)
		groupIDs = append(groupIDs, group.ID)
	}
	createSnapshotRule(t, ctx, "oversized-aggregate", snapshotIPMatchGraphForGroups(groupIDs))

	_, err = buildSnapshotWAFDocument(ctx, nil)
	require.ErrorContains(t, err, "WAF IP group snapshot size")
	require.ErrorContains(t, err, "exceeds the limit")
}

func TestWAFGraphSnapshotPreservesOrderAndGraphReferences(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	route := &model.ProxyRoute{SiteName: "ordered.example.com", OriginURL: "http://origin:8080", Upstreams: `["http://origin:8080"]`, Enabled: true}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	createSnapshotZoneDomains(t, ctx, route, route.SiteName)

	referenced := &model.OpenFlareWAFIPGroup{Name: "referenced", Type: "manual", Enabled: true, IPList: `["192.0.2.1"]`}
	unused := &model.OpenFlareWAFIPGroup{Name: "unused", Type: "manual", Enabled: true, IPList: `["198.51.100.1"]`}
	require.NoError(t, db.DB(ctx).Create(referenced).Error)
	require.NoError(t, db.DB(ctx).Create(unused).Error)

	customA := createSnapshotRule(t, ctx, "custom-a", waf.DefaultRuleGraph())
	customB := createSnapshotRule(t, ctx, "custom-b", snapshotIPMatchGraph(referenced.ID))
	require.NoError(t, cpsecurity.ReplaceWAFSiteRuleGroupBindings(ctx, route.ID, []uint{customB.ID, customA.ID}))

	snapshot, err := buildSnapshotWAFDocument(ctx, []snapshotRoute{{ID: route.ID, SiteName: route.SiteName}})
	require.NoError(t, err)
	require.Len(t, snapshot.Bindings, 1)
	assert.Equal(t, []uint{customB.ID, customA.ID}, snapshot.Bindings[0].RuleGroupIDs)
	require.Len(t, snapshot.IPGroups, 1)
	assert.Equal(t, referenced.ID, snapshot.IPGroups[0].ID)

	var customBSnapshot *waf.CompiledRuleGroup
	for index := range snapshot.RuleGroups {
		if snapshot.RuleGroups[index].ID == customB.ID {
			customBSnapshot = &snapshot.RuleGroups[index]
		}
	}
	require.NotNil(t, customBSnapshot)
	assert.Equal(t, "start", customBSnapshot.Graph.Entry)
	assert.Equal(t, waf.RuleNodeIPMatch, customBSnapshot.Graph.Nodes["match"].Type)
	raw, err := json.Marshal(customBSnapshot)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "position")
	assert.NotContains(t, string(raw), "ip_whitelist")
}

func TestWAFGraphSnapshotEncodesEmptyBindingsAsArrays(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	route := &model.ProxyRoute{SiteName: "empty-binding.example.com", OriginURL: "http://origin:8080", Upstreams: `["http://origin:8080"]`, Enabled: true}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	createSnapshotZoneDomains(t, ctx, route, route.SiteName)

	snapshot, err := buildSnapshotWAFDocument(ctx, []snapshotRoute{{ID: route.ID, SiteName: route.SiteName}})
	require.NoError(t, err)
	require.Len(t, snapshot.Bindings, 1)
	require.NotNil(t, snapshot.Bindings[0].RuleGroupIDs)

	raw, err := json.Marshal(snapshot)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"rule_group_ids":[]`)
	assert.NotContains(t, string(raw), `"rule_group_ids":null`)
}

func TestBuildSnapshotRejectsInvalidWAFGraph(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	invalid := &model.OpenFlareWAFRuleGroup{Name: "invalid", Enabled: true, Graph: `{"schema_version":1,"nodes":[],"edges":[]}`, Revision: 1}
	require.NoError(t, db.DB(ctx).Create(invalid).Error)
	_, err := buildSnapshotWAFDocument(ctx, nil)
	require.ErrorContains(t, err, "invalid")
}

func createSnapshotRule(t *testing.T, ctx context.Context, name string, graph waf.RuleGraph) *model.OpenFlareWAFRuleGroup {
	t.Helper()
	raw, err := json.Marshal(graph)
	require.NoError(t, err)
	rule := &model.OpenFlareWAFRuleGroup{Name: name, Enabled: true, Graph: string(raw), Revision: 1}
	require.NoError(t, db.DB(ctx).Create(rule).Error)
	return rule
}

func snapshotIPMatchGraph(ipGroupID uint) waf.RuleGraph {
	return snapshotIPMatchGraphForGroups([]uint{ipGroupID})
}

func snapshotIPMatchGraphForGroups(ipGroupIDs []uint) waf.RuleGraph {
	config, _ := json.Marshal(waf.IPMatchConfig{IPGroupIDs: ipGroupIDs})
	return waf.RuleGraph{SchemaVersion: waf.RuleGraphSchemaVersion, Nodes: []waf.RuleNode{
		{ID: "start", Type: waf.RuleNodeStart, Position: waf.RulePosition{X: 1, Y: 2}, Config: json.RawMessage(`{}`)},
		{ID: "match", Type: waf.RuleNodeIPMatch, Position: waf.RulePosition{X: 3, Y: 4}, Config: config},
		{ID: "allow", Type: waf.RuleNodeAllow, Position: waf.RulePosition{X: 5, Y: 6}, Config: json.RawMessage(`{}`)},
	}, Edges: []waf.RuleEdge{
		{ID: "e1", Source: "start", SourceHandle: "next", Target: "match"},
		{ID: "e2", Source: "match", SourceHandle: "true", Target: "allow"},
		{ID: "e3", Source: "match", SourceHandle: "false", Target: "allow"},
	}}
}

func snapshotPoWGraph() waf.RuleGraph {
	config, _ := json.Marshal(waf.PoWNodeConfig{Algorithm: "fast", Difficulty: 4, SessionTTL: 600, ChallengeTTL: 300})
	return waf.RuleGraph{SchemaVersion: waf.RuleGraphSchemaVersion, Nodes: []waf.RuleNode{
		{ID: "start", Type: waf.RuleNodeStart, Config: json.RawMessage(`{}`)},
		{ID: "pow", Type: waf.RuleNodePoW, Config: config},
		{ID: "allow", Type: waf.RuleNodeAllow, Config: json.RawMessage(`{}`)},
	}, Edges: []waf.RuleEdge{
		{ID: "e1", Source: "start", SourceHandle: "next", Target: "pow"},
		{ID: "e2", Source: "pow", SourceHandle: "next", Target: "allow"},
	}}
}

func TestWAFSnapshotResolvesCurrentAttackGroupLevels(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	group := model.OpenFlareAttackGroup{Name: "Ruleset", Levels: map[string]string{"sql_injection": "observe", "malformed_http": "off"}}
	require.NoError(t, cpsecurity.SaveAttackGroup(ctx, &group))
	graph := waf.DefaultRuleGraph()
	graph.Nodes = append(graph.Nodes, waf.RuleNode{
		ID: "inspect", Type: waf.RuleNodeSecurityCheck,
		Config: json.RawMessage(fmt.Sprintf(`{"attack_group_id":%d}`, group.ID)),
	}, waf.RuleNode{Type: waf.RuleNodeBlock, ID: "block", Config: json.RawMessage(`{"status_code":403}`)})
	graph.Edges = []waf.RuleEdge{
		{ID: "start", Source: "start", Target: "inspect", SourceHandle: "next"},
		{ID: "pass", Source: "inspect", Target: "allow", SourceHandle: "true"},
		{ID: "deny", Source: "inspect", Target: "block", SourceHandle: "false"},
	}
	createSnapshotRule(t, ctx, "ruleset fixture", graph)
	for _, scenario := range []struct {
		level             string
		ruleOverrides     map[string]string
		expectedOverrides string
	}{
		{level: "observe"},
		{level: "strict", ruleOverrides: map[string]string{"942100": "observe"}, expectedOverrides: `,"rule_overrides":{"942100":"observe"}`},
		{level: "balanced", expectedOverrides: `,"rule_overrides":{"942100":"observe"}`},
		{level: "essential", expectedOverrides: `,"rule_overrides":{"942100":"observe"}`},
		{level: "strict", ruleOverrides: map[string]string{}},
	} {
		level := scenario.level
		group.Levels["sql_injection"] = level
		group.Levels["csrf"] = level
		_, err := waf.SaveAttackGroup(ctx, group.ID, waf.AttackGroupInput{
			Name: group.Name, Levels: group.Levels, RuleOverrides: scenario.ruleOverrides,
		})
		require.NoError(t, err)
		snapshot, err := buildSnapshotWAFDocument(ctx, nil)
		require.NoError(t, err)
		require.Len(t, snapshot.RuleGroups, 1)
		node := snapshot.RuleGroups[0].Graph.Nodes["inspect"]
		require.Equal(t, waf.RuleNodeType("attack_protection"), node.Type)
		compiled, err := json.Marshal(node.Config)
		require.NoError(t, err)
		require.JSONEq(t, fmt.Sprintf(`{"id":%d,"name":"Ruleset","levels":{"sql_injection":%q,"csrf":%q}%s}`, group.ID, level, level, scenario.expectedOverrides), string(compiled))
	}
}
