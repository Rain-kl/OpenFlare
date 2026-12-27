// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/model"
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
	var compiledDoc JDMDocument
	require.NoError(t, json.Unmarshal([]byte(compiled), &compiledDoc))
	require.Len(t, compiledDoc.Nodes, 5)
	swContent, err := parseSwitchContent(compiledDoc.Nodes[1].Content)
	require.NoError(t, err)
	assert.Equal(t, `client.country == "CN" && client.asn in [4134, 4809]`, swContent.Statements[0].Condition)
	assert.Equal(t, "", swContent.Statements[1].Condition)
	assert.Contains(t, compiled, `"filters.tags"`)
	assert.Contains(t, compiled, `"max_answers"`)
	assert.Contains(t, compiled, `"ttl"`)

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
	target := " ABC.CDN.Example.NET. "
	graph := FlowGraph{
		Nodes: []FlowNode{
			{ID: "in", Type: "input"},
			{ID: "routes", Type: "condition", Data: FlowNodeData{Cases: []FlowSwitchCase{
				{ID: "cdn", Match: []FlowPredicate{{Field: "ip", Values: []string{"203.0.113.5"}}}},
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
			{ID: "cdn-action", Type: "action", Data: FlowNodeData{TargetCNAME: &target, TTL: intPtr(90)}},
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

	require.Equal(t, []string{"abc.cdn.example.net"}, AliasTargets(compiled))
	cases := graph.Nodes[1].Data.Cases
	cases[0], cases[1] = cases[1], cases[0]
	_, err = CompileFlowGraphToJDM(graph)
	require.ErrorContains(t, err, "qtype")
	cases[0], cases[1] = cases[1], cases[0]
	graph.Nodes[1].Data.Cases[4].Match[2].Values = []string{"["}
	_, err = CompileFlowGraphToJDM(graph)
	require.ErrorContains(t, err, "invalid ASN name pattern")
}

func TestAliasDefaultAndNestedFamilyConditions(t *testing.T) {
	target := "external.example.net"
	graph := FlowGraph{
		Nodes: []FlowNode{
			{ID: "in", Type: "input"},
			{ID: "place", Type: "condition", Data: FlowNodeData{Cases: []FlowSwitchCase{{ID: "local", Condition: `client.country == "CN"`}, {ID: "external"}}}},
			{ID: "family", Type: "condition", Data: FlowNodeData{Cases: []FlowSwitchCase{{ID: "v6", Condition: `qtype == "AAAA"`}, {ID: "other"}}}},
			{ID: "empty", Type: "action", Data: FlowNodeData{NoData: true}},
			{ID: "ip", Type: "action", Data: FlowNodeData{Filters: &PolicyFilters{Tags: []string{"cn2"}}}},
			{ID: "alias", Type: "action", Data: FlowNodeData{TargetCNAME: &target}},
			{ID: "out", Type: "output"},
		},
		Edges: []FlowEdge{
			{Source: "in", Target: "place"},
			{Source: "place", SourceHandle: "local", Target: "family"},
			{Source: "place", SourceHandle: "external", Target: "alias"},
			{Source: "family", SourceHandle: "v6", Target: "empty"},
			{Source: "family", SourceHandle: "other", Target: "ip"},
			{Source: "empty", Target: "out"}, {Source: "ip", Target: "out"}, {Source: "alias", Target: "out"},
		},
	}
	compiled, err := CompileFlowGraphToJDM(graph)
	require.NoError(t, err)
	require.Equal(t, []string{target}, AliasTargets(compiled))
	_, err = buildPolicyModel(nil, PolicyInput{Name: "self", ScopeType: "domains", ScopeDomains: []string{target}, StrategyType: "custom", Config: PolicyConfig{Graph: &graph}})
	require.ErrorContains(t, err, "CNAME target matches")
	graph.Nodes[1].Data.Cases[0].Condition = `client.ip_family == "ipv4"`
	_, err = CompileFlowGraphToJDM(graph)
	require.ErrorContains(t, err, "place/local")
	graph.Nodes[1].Data.Cases[0].Condition = `client.country == "CN"`
	graph.Nodes[5].Data.NoData = true
	_, err = CompileFlowGraphToJDM(graph)
	require.ErrorContains(t, err, "alias")
	graph.Nodes[5].Data.NoData = false
	for _, bad := range []string{"", "x", "*.example.net", "https://cdn.example.org", "example.net:80", "example.net/path", "1.2.3.4", "::1", "-cdn.example.net"} {
		target = bad
		_, err = CompileFlowGraphToJDM(graph)
		require.ErrorContains(t, err, "alias")
	}
}
