// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolPtr(b bool) *bool { return &b }
func intPtr(i int) *int    { return &i }

func TestCompilePresetAndFlowGraphJDM(t *testing.T) {
	// Preset schema check (zen-engine 2.x expressionNode uses "key" and "value").
	presetJSON, err := CompilePresetJDM(model.DNSPolicyStrategySmart, PolicyConfig{
		Mode:          "smart",
		Weights:       PolicyWeights{Latency: 0.6, Load: 0.25, Geo: 0.15},
		UseTagWeights: true,
		Filters:       PolicyFilters{Tags: []string{"optimized"}},
	})
	require.NoError(t, err)

	var doc JDMDocument
	require.NoError(t, json.Unmarshal([]byte(presetJSON), &doc))
	require.Len(t, doc.Nodes, 3)
	assert.Contains(t, presetJSON, `"key":"mode"`)
	assert.Contains(t, presetJSON, `"key":"filters.tags"`)
	assert.NotContains(t, presetJSON, `"field":`)

	// Visual FlowGraph with switch branching -> action nodes -> output.
	graph := FlowGraph{
		Nodes: []FlowNode{
			{ID: "in", Type: "input", Label: "Input"},
			{
				ID:   "sw",
				Type: "condition",
				Data: FlowNodeData{
					HitPolicy: "first",
					Cases: []FlowSwitchCase{
						{ID: "cn_opt", Label: "China Telecom/Unicom", Condition: `client.country == "CN" && client.asn in [4134, 4809]`},
						{ID: "fallback", Label: "Default", Condition: ""},
					},
				},
			},
			{
				ID:   "act_cn",
				Type: "action",
				Data: FlowNodeData{
					Mode:          "smart",
					Weights:       &PolicyWeights{Latency: 0.7, Load: 0.2, Geo: 0.1},
					UseTagWeights: boolPtr(true),
					Filters:       &PolicyFilters{Tags: []string{"optimized"}},
					MaxAnswers:    intPtr(3),
					TTL:           intPtr(120),
				},
			},
			{
				ID:   "act_default",
				Type: "action",
				Data: FlowNodeData{
					Mode:          "load_balance",
					UseTagWeights: boolPtr(false),
					MaxAnswers:    intPtr(1),
				},
			},
			{ID: "out", Type: "output", Label: "Output"},
		},
		Edges: []FlowEdge{
			{ID: "e1", Source: "in", Target: "sw"},
			{ID: "e2", Source: "sw", SourceHandle: "cn_opt", Target: "act_cn"},
			{ID: "e3", Source: "sw", SourceHandle: "fallback", Target: "act_default"},
			{ID: "e4", Source: "act_cn", Target: "out"},
			{ID: "e5", Source: "act_default", Target: "out"},
		},
	}

	compiled, err := CompileFlowGraphToJDM(graph)
	require.NoError(t, err)

	base := PolicyDecision{Mode: "smart", MaxAnswers: 2, TTL: 30}
	cnRes, err := EvaluateJDM(compiled, base, EvalContext{Country: "CN", ASN: 4134, IPFamily: "ipv4", Domain: "app.example.com", QType: "A"})
	require.NoError(t, err)
	assert.Equal(t, "smart", cnRes.Mode)
	assert.InDelta(t, 0.7, cnRes.Weights.Latency, 1e-6)
	assert.Equal(t, []string{"optimized"}, cnRes.Filters.Tags)
	assert.Equal(t, 3, cnRes.MaxAnswers)
	assert.Equal(t, 120, cnRes.TTL)
	assert.True(t, cnRes.UseTagWeights)

	usRes, err := EvaluateJDM(compiled, base, EvalContext{Country: "US", ASN: 15169, IPFamily: "ipv4", Domain: "app.example.com", QType: "A"})
	require.NoError(t, err)
	assert.Equal(t, "load_balance", usRes.Mode)
	assert.False(t, usRes.UseTagWeights)

	input := SelectInput{
		Domain: "app.example.com",
		QType:  "A",
		Policy: protocol.DNSSnapshotPolicy{
			StrategyType: model.DNSPolicyStrategyCustom, MaxAnswers: 2, TTL: 30, JDMJSON: compiled,
		},
		Nodes: []protocol.DNSSnapshotNode{
			{NodeID: "cn-1", IPv4: "192.0.2.1", Status: "online", Tags: []protocol.DNSSnapshotTag{{Slug: "optimized"}}},
			{NodeID: "cn-2", IPv4: "192.0.2.2", Status: "online", Tags: []protocol.DNSSnapshotTag{{Slug: "optimized"}}},
			{NodeID: "cn-3", IPv4: "192.0.2.3", Status: "online", Tags: []protocol.DNSSnapshotTag{{Slug: "optimized"}}},
			{NodeID: "intl", IPv4: "192.0.2.4", Status: "online"},
		},
		Client: qualityapi.ClientProfile{CountryISO: "CN", ASN: 4134},
	}
	cnSelection := SelectNodes(input)
	assert.Len(t, cnSelection.Answers, 3)
	assert.Equal(t, 120, cnSelection.TTL)
	input.Client = qualityapi.ClientProfile{CountryISO: "US", ASN: 15169}
	usSelection := SelectNodes(input)
	assert.Len(t, usSelection.Answers, 1)
	assert.Equal(t, 30, usSelection.TTL)

	graph.Nodes[3].Data.MaxAnswers = nil
	input.Policy.JDMJSON, err = CompileFlowGraphToJDM(graph)
	require.NoError(t, err)
	assert.Len(t, SelectNodes(input).Answers, 2)

	graph.Nodes[3].Data.MaxAnswers = intPtr(17)
	_, err = CompileFlowGraphToJDM(graph)
	require.EqualError(t, err, errPolicyMaxAnswersInvalid)
	graph.Nodes[3].Data.MaxAnswers = nil
	graph.Nodes[3].Data.TTL = intPtr(9)
	_, err = CompileFlowGraphToJDM(graph)
	require.EqualError(t, err, errPolicyTTLInvalid)
}

func TestValidateJDMJSONCachesValidatedDocuments(t *testing.T) {
	compiled, err := CompilePresetJDM(model.DNSPolicyStrategySmart, DefaultPolicyConfig(model.DNSPolicyStrategySmart))
	require.NoError(t, err)
	first, err := ValidateJDMJSON(compiled)
	require.NoError(t, err)
	second, err := ValidateJDMJSON(compiled)
	require.NoError(t, err)
	assert.Same(t, first, second, "repeated DNS queries must reuse the validated document")

	_, err = ValidateJDMJSON("{not-json")
	require.Error(t, err)
}

func TestValidateJDMRejectsCyclesAndBrokenGraphs(t *testing.T) {
	cycle := `{"nodes":[{"id":"in","name":"In","type":"inputNode"},{"id":"a","name":"A","type":"expressionNode","content":{"expressions":[]}},{"id":"out","name":"Out","type":"outputNode"}],"edges":[{"id":"e1","sourceId":"in","targetId":"a"},{"id":"e2","sourceId":"a","targetId":"a"},{"id":"e3","sourceId":"a","targetId":"out"}]}`
	_, err := ValidateJDMJSON(cycle)
	require.Error(t, err)

	missingOutput := `{"nodes":[{"id":"in","name":"In","type":"inputNode"}],"edges":[]}`
	_, err = ValidateJDMJSON(missingOutput)
	require.Error(t, err)
}

func TestVisualBranchRouting(t *testing.T) {
	graph := FlowGraph{
		Nodes: []FlowNode{
			{ID: "in", Type: "input"},
			{ID: "routes", Type: "condition", Data: FlowNodeData{Cases: []FlowSwitchCase{
				{ID: "suppress", Match: []FlowPredicate{
					{Field: "area", Values: []string{"mainland_china"}},
					{Field: "qtype", Values: []string{"AAAA"}},
				}},
				{ID: "pinned", Match: []FlowPredicate{{Field: "ip", Values: []string{"203.0.113.4", "2001:db8:100::/48"}}}},
				{ID: "peak", Match: []FlowPredicate{
					{Field: "area", Values: []string{"mainland_china"}},
					{Field: "time", Start: "20:00", End: "00:00", TimeZone: "Asia/Shanghai"},
				}},
				{ID: "domestic", Match: []FlowPredicate{
					{Field: "country", Values: []string{"CN"}},
					{Field: "asn", Values: []string{"AS4134"}},
					{Field: "asn_name", Operator: "regex", Values: []string{`(?i)^chinanet\s+network$`}},
				}},
				{ID: "international"},
			}}},
			{ID: "suppress-action", Type: "action", Data: FlowNodeData{NoData: true}},
			{ID: "pinned-action", Type: "action", Data: FlowNodeData{
				StrictPool: true, Filters: &PolicyFilters{NodeIDs: []string{"pinned"}},
			}},
			{ID: "peak-action", Type: "action", Data: FlowNodeData{
				StrictPool: true, Filters: &PolicyFilters{NodeIDs: []string{"us-cn2"}}, TTL: intPtr(30), MaxAnswers: intPtr(1),
			}},
			{ID: "domestic-action", Type: "action", Data: FlowNodeData{
				Mode: "load_balance", Filters: &PolicyFilters{Tags: []string{"hk-cn2"}}, MaxAnswers: intPtr(3), TTL: intPtr(60),
				Backup: &AnswerPool{Filters: PolicyFilters{Tags: []string{"us-cn2"}}, MaxAnswers: intPtr(1), TTL: intPtr(30), Overflow: true},
			}},
			{ID: "international-action", Type: "action", Data: FlowNodeData{
				Filters:    &PolicyFilters{Exclude: &PoolExclusions{Tags: []string{"hk-cn2", "us-cn2"}, NodeIDs: []string{"pinned"}}},
				MaxAnswers: intPtr(1),
			}},
			{ID: "out", Type: "output"},
		},
		Edges: []FlowEdge{{ID: "input", Source: "in", Target: "routes"}},
	}
	for _, branch := range graph.Nodes[1].Data.Cases {
		action := branch.ID + "-action"
		graph.Edges = append(graph.Edges,
			FlowEdge{ID: branch.ID, Source: "routes", SourceHandle: branch.ID, Target: action},
			FlowEdge{ID: action, Source: action, Target: "out"},
		)
	}
	compiled, err := CompileFlowGraphToJDM(graph)
	require.NoError(t, err)
	fixture, err := os.ReadFile("../../../../components/dns/src/testdata/branch-routing.jdm.json")
	require.NoError(t, err)
	require.JSONEq(t, string(fixture), compiled)

	nodes := []protocol.DNSSnapshotNode{
		{NodeID: "hk-1", IPv4: "192.0.2.1", Status: "online", Tags: []protocol.DNSSnapshotTag{{Slug: "hk-cn2"}}, CPUUsagePercent: 80},
		{NodeID: "hk-2", IPv4: "192.0.2.2", Status: "online", Tags: []protocol.DNSSnapshotTag{{Slug: "hk-cn2"}}, BandwidthMbps: 80, CapacityBandwidthMbps: 100},
		{NodeID: "hk-3", IPv4: "192.0.2.3", Status: "online", Tags: []protocol.DNSSnapshotTag{{Slug: "hk-cn2"}}, ActiveConnections: 80, CapacityConnections: 100},
		{NodeID: "us-cn2", IPv4: "192.0.2.4", Status: "online", Tags: []protocol.DNSSnapshotTag{{Slug: "us-cn2"}}},
		{NodeID: "intl", IPv4: "192.0.2.5", IPv6: "2001:db8::5", Status: "online"},
		{NodeID: "pinned", IPv4: "192.0.2.6", Status: "online"},
	}
	input := SelectInput{
		Client:    qualityapi.ClientProfile{ClientIP: "223.5.5.5", CountryISO: "CN", ASN: 4134, ASNName: "CHINANET Network"},
		ClientKey: "223.5.5.0/24", Domain: "edge.example.com", QType: "A", Nodes: nodes,
		Now:    time.Date(2026, time.December, 3, 11, 59, 0, 0, time.UTC),
		Policy: protocol.DNSSnapshotPolicy{StrategyType: "custom", MaxAnswers: 2, TTL: 45, JDMJSON: compiled},
	}
	main := SelectNodes(input)
	require.NoError(t, main.Err)
	require.Len(t, main.Answers, 3)
	require.Equal(t, 60, main.TTL)
	input.Now = input.Now.Add(time.Minute)
	peak := SelectNodes(input)
	require.NoError(t, peak.Err)
	require.Len(t, peak.Answers, 1)
	require.Equal(t, "us-cn2", peak.Answers[0].NodeID)
	require.False(t, peak.FallbackUsed)
	input.Now = input.Now.Add(4 * time.Hour)

	nodes[0].CPUUsagePercent, nodes[1].BandwidthMbps, nodes[2].ActiveConnections = 81, 81, 81
	overflow := SelectNodes(input)
	require.NoError(t, overflow.Err)
	require.Len(t, overflow.Answers, 1)
	require.Equal(t, "us-cn2", overflow.Answers[0].NodeID)
	require.Equal(t, "branch_backup_pool", overflow.FallbackReason)
	require.Equal(t, 30, overflow.TTL)

	nodes[3].Status = "offline"
	drained := SelectNodes(input)
	require.NoError(t, drained.Err)
	require.Empty(t, drained.Answers)

	input.QType = "AAAA"
	suppressed := SelectNodes(input)
	require.NoError(t, suppressed.Err)
	require.Empty(t, suppressed.Answers)

	input.Client = qualityapi.ClientProfile{ClientIP: "203.0.113.4"}
	intlIPv6 := SelectNodes(input)
	require.NoError(t, intlIPv6.Err)
	require.Empty(t, intlIPv6.Answers)
	input.QType = "A"
	pinned := SelectNodes(input)
	require.NoError(t, pinned.Err)
	require.Len(t, pinned.Answers, 1)
	require.Equal(t, "pinned", pinned.Answers[0].NodeID)

	sourceBits := uint8(24)
	input.ECSSourceBits = &sourceBits
	intl := SelectNodes(input)
	require.NoError(t, intl.Err)
	require.Len(t, intl.Answers, 1)
	require.Equal(t, "intl", intl.Answers[0].NodeID)
	require.Equal(t, 45, intl.TTL)

	graph.Nodes[1].Data.Cases[3].Match[2].Values = []string{"["}
	_, err = CompileFlowGraphToJDM(graph)
	require.ErrorContains(t, err, "invalid ASN name pattern")
}
