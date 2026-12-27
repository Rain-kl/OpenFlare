// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	cpidentity "github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestSmartDNSCustomPolicyControlAcrossRESTAndMCP(t *testing.T) {
	server, database := automationTestServer(t, false)
	client := server.Client()
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar, _ = cookiejar.New(nil)

	const redirect = "http://127.0.0.1:4321/callback"
	apiURL, mcpURL := server.URL+"/api/v1/automation", server.URL+"/mcp"
	restWrite := authorizeTestClient(t, client, server.URL, cliClientID, redirect, apiURL, "connection:read dns:read dns:write", "operate")
	restRead := authorizeTestClient(t, client, server.URL, cliClientID, redirect, apiURL, "connection:read dns:read", "read")
	mcpClientID := registerTestClient(t, client, server.URL, "https://client.example/oauth/callback")
	mcpTokens := authorizeTestClient(t, client, server.URL, mcpClientID, "https://client.example/oauth/callback", mcpURL, "dns:read dns:write", "operate")
	info := testOperation[ConnectionInfo](t, client, apiURL, restWrite.AccessToken, "", http.MethodGet, "/connection", "", "", http.StatusOK)

	ctx := t.Context()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "smartdns-policy-test", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: mcpURL, HTTPClient: &http.Client{Transport: authorizationTransport{base: client.Transport, token: mcpTokens.AccessToken}}, DisableStandaloneSSE: true,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close()) })

	callMCP := func(name string, args map[string]any, expectSuccess bool) []byte {
		t.Helper()
		res, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, callErr)
		if expectSuccess && res.IsError {
			encoded, _ := json.Marshal(res.Content)
			t.Fatalf("%s returned error: %s", name, encoded)
		}
		require.Equalf(t, !expectSuccess, res.IsError, "%s unexpectedly succeeded", name)
		if !expectSuccess {
			return nil
		}
		raw, marshalErr := json.Marshal(res.StructuredContent)
		require.NoError(t, marshalErr)
		return raw
	}

	target := "edge.cdn.example.net"
	ttl30, max1, ttl60, max3, ttl90 := 30, 1, 60, 3, 90
	graph := &cpdns.FlowGraph{
		Nodes: []cpdns.FlowNode{
			{ID: "in", Type: "input", Label: "Request"},
			{
				ID:   "region",
				Type: "condition",
				Data: cpdns.FlowNodeData{
					HitPolicy: "first",
					Cases: []cpdns.FlowSwitchCase{
						{ID: "cn", Label: "Mainland", Match: []cpdns.FlowPredicate{{Field: "area", Values: []string{"mainland_china"}}}},
						{ID: "fallback", Label: "External"},
					},
				},
			},
			{
				ID:   "cn_family",
				Type: "condition",
				Data: cpdns.FlowNodeData{
					HitPolicy: "first",
					Cases: []cpdns.FlowSwitchCase{
						{ID: "v6", Match: []cpdns.FlowPredicate{{Field: "qtype", Values: []string{"AAAA"}}}},
						{ID: "v4"},
					},
				},
			},
			{ID: "nodata", Type: "action", Data: cpdns.FlowNodeData{NoData: true}},
			{
				ID:   "domestic",
				Type: "action",
				Data: cpdns.FlowNodeData{
					Mode:    "smart",
					Weights: &cpdns.PolicyWeights{Latency: 0.7, Load: 0.2, Geo: 0.1},
					Filters: &cpdns.PolicyFilters{
						NodeIDs:   []string{},
						Countries: []string{},
						Tags:      []string{"hk-cn2"},
						Exclude:   &cpdns.PoolExclusions{NodeIDs: []string{}, Countries: []string{}, Tags: []string{"blocked"}},
					},
					MaxAnswers: &max3,
					TTL:        &ttl60,
					Backup: &cpdns.AnswerPool{
						Filters:    cpdns.PolicyFilters{NodeIDs: []string{}, Countries: []string{}, Tags: []string{"us-cn2"}},
						MaxAnswers: &max1,
						TTL:        &ttl30,
						Overflow:   true,
					},
				},
			},
			{ID: "alias", Type: "action", Data: cpdns.FlowNodeData{TargetCNAME: &target, TTL: &ttl90}},
			{ID: "out", Type: "output", Label: "Answer"},
		},
		Edges: []cpdns.FlowEdge{
			{ID: "e1", Source: "in", Target: "region"},
			{ID: "e2", Source: "region", SourceHandle: "cn", Target: "cn_family"},
			{ID: "e3", Source: "region", SourceHandle: "fallback", Target: "alias"},
			{ID: "e4", Source: "cn_family", SourceHandle: "v6", Target: "nodata"},
			{ID: "e5", Source: "cn_family", SourceHandle: "v4", Target: "domestic"},
			{ID: "e6", Source: "nodata", Target: "out"},
			{ID: "e7", Source: "domestic", Target: "out"},
			{ID: "e8", Source: "alias", Target: "out"},
		},
	}

	baseline := callJSONOp[SmartDNSPolicyList](t, client, apiURL, restRead.AccessToken, "", http.MethodGet, "/smartdns/policies", "", "", http.StatusOK)
	baselineCount := len(baseline.Results)

	// Dry-run validates custom flow graph and reports compiled JDM + CNAME targets without persisting.
	payload := map[string]any{
		"dry_run":       true,
		"name":          "Regional Split",
		"description":   "CN A-only, overseas CDN CNAME",
		"scope_type":    "domains",
		"scope_domains": []string{"www.example.com"},
		"strategy_type": "custom",
		"priority":      10,
		"ttl":           60,
		"max_answers":   2,
		"enabled":       false,
		"config":        map[string]any{"graph": graph},
	}
	var dryRun SmartDNSPolicySaveResult
	require.NoError(t, json.Unmarshal(callMCP("openflare_smartdns_policy_save", payload, true), &dryRun))
	require.Equal(t, "validated", dryRun.State)
	require.Nil(t, dryRun.Policy)
	require.Equal(t, []string{target}, dryRun.CNAMETargets)
	require.Contains(t, dryRun.CompiledJDM, "pools.r")

	afterDryRun := callJSONOp[SmartDNSPolicyList](t, client, apiURL, restRead.AccessToken, "", http.MethodGet, "/smartdns/policies", "", "", http.StatusOK)
	require.Len(t, afterDryRun.Results, baselineCount)

	// Nonexistent policy_id on dry_run returns 404.
	missingBody, err := json.Marshal(map[string]any{"policy_id": "999999", "dry_run": true, "name": "Missing"})
	require.NoError(t, err)
	testOperationRaw(t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodPost, "/smartdns/policies", string(missingBody), requestID(), http.StatusNotFound)

	// Scope domain matching CNAME target is rejected.
	selfMatch := map[string]any{
		"dry_run": true, "name": "Self Loop", "scope_type": "domains", "scope_domains": []string{target},
		"strategy_type": "custom", "config": map[string]any{"graph": graph},
	}
	callMCP("openflare_smartdns_policy_save", selfMatch, false)

	// Enabling a CNAME policy without connected CNAME-capable openflare-dns instances returns conflict.
	payload["dry_run"] = false
	payload["enabled"] = true
	enabledBody, err := json.Marshal(payload)
	require.NoError(t, err)
	testOperationRaw(t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodPost, "/smartdns/policies", string(enabledBody), requestID(), http.StatusConflict)

	// Saving disabled succeeds and persists the graph, exclusions, backup pool, and compiled JDM.
	payload["enabled"] = false
	var created SmartDNSPolicySaveResult
	require.NoError(t, json.Unmarshal(callMCP("openflare_smartdns_policy_save", payload, true), &created))
	require.Equal(t, savedState, created.State)
	require.NotNil(t, created.Policy)
	require.Equal(t, []string{target}, created.CNAMETargets)
	require.False(t, created.Policy.Enabled)
	policyID := strconv.FormatUint(uint64(created.Policy.ID), 10)

	// Single-policy lookup returns detail with non-nil filter slices so round-tripping passes schema validation.
	rawDetail := callMCP("openflare_smartdns_policy_list", map[string]any{"policy_id": policyID}, true)
	require.NotContains(t, string(rawDetail), `"node_ids":null`)
	require.NotContains(t, string(rawDetail), `"countries":null`)
	require.NotContains(t, string(rawDetail), `"tags":null`)
	var fetched SmartDNSPolicyList
	require.NoError(t, json.Unmarshal(rawDetail, &fetched))
	require.NotNil(t, fetched.Detail)
	require.Equal(t, []string{target}, fetched.Results[0].CNAMETargets)
	require.NotNil(t, fetched.Detail.Config.Graph)

	// Round-trip detail.config back to policy_save with policy_id to update metadata and increment revision.
	var roundTripConfig map[string]any
	cfgJSON, err := json.Marshal(fetched.Detail.Config)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(cfgJSON, &roundTripConfig))
	updatePayload := map[string]any{
		"policy_id":     policyID,
		"name":          "Regional Split v2",
		"scope_type":    "all",
		"scope_domains": []string{},
		"strategy_type": "custom",
		"config":        roundTripConfig,
		"jdm_json":      fetched.Detail.JDMJSON,
	}
	var updated SmartDNSPolicySaveResult
	require.NoError(t, json.Unmarshal(callMCP("openflare_smartdns_policy_save", updatePayload, true), &updated))
	require.Equal(t, created.Policy.Revision+1, updated.Policy.Revision)
	require.Equal(t, "Regional Split v2", updated.Policy.Name)
	require.False(t, updated.Policy.Enabled)

	// Raw JDM custom policy creation and invalid cycle rejection.
	rawJDM := `{"nodes":[{"id":"in","name":"In","type":"inputNode"},{"id":"expr","name":"Expr","type":"expressionNode","content":{"expressions":[{"id":"m","key":"mode","value":"\"load_balance\""}]}} ,{"id":"out","name":"Out","type":"outputNode"}],"edges":[{"id":"e1","sourceId":"in","targetId":"expr"},{"id":"e2","sourceId":"expr","targetId":"out"}]}`
	rawBody, err := json.Marshal(map[string]any{"name": "Raw JDM", "strategy_type": "custom", "jdm_json": rawJDM})
	require.NoError(t, err)
	rawSaved := callJSONOp[SmartDNSPolicySaveResult](t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodPost, "/smartdns/policies", string(rawBody), requestID(), http.StatusOK)
	rawPolicyID := strconv.FormatUint(uint64(rawSaved.Policy.ID), 10)
	require.True(t, rawSaved.Policy.Enabled)

	cycleBody, err := json.Marshal(map[string]any{
		"name": "Bad Cycle", "strategy_type": "custom",
		"jdm_json": `{"nodes":[{"id":"in","name":"In","type":"inputNode"},{"id":"a","name":"A","type":"expressionNode","content":{"expressions":[]}},{"id":"out","name":"Out","type":"outputNode"}],"edges":[{"id":"e1","sourceId":"in","targetId":"a"},{"id":"e2","sourceId":"a","targetId":"a"},{"id":"e3","sourceId":"a","targetId":"out"}]}`,
	})
	require.NoError(t, err)
	testOperationRaw(t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodPost, "/smartdns/policies", string(cycleBody), requestID(), http.StatusBadRequest)

	// Default policy cannot be deleted; unlinked non-default policy deletes cleanly and 404s on repeat.
	testOperationRaw(t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodPost, "/smartdns/policies/"+rawPolicyID+"/default", "", requestID(), http.StatusOK)
	testOperationRaw(t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodDelete, "/smartdns/policies/"+rawPolicyID, "", requestID(), http.StatusBadRequest)

	// Policy referenced by Cloudflare pointing group cannot be deleted (409).
	group := fixtures.CFPointingGroup{Name: "SmartDNS Ref", TargetMode: fixtures.CFPointingTargetModeSmartDNS, SmartDNSPolicyID: &created.Policy.ID}
	require.NoError(t, database.Create(&group).Error)
	testOperationRaw(t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodDelete, "/smartdns/policies/"+policyID, "", requestID(), http.StatusConflict)
	require.NoError(t, database.Delete(&group).Error)

	deleted := callJSONOp[SmartDNSResourceState](t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodDelete, "/smartdns/policies/"+policyID, "", requestID(), http.StatusOK)
	require.Equal(t, stateDeleted, deleted.State)
	testOperationRaw(t, client, apiURL, restWrite.AccessToken, info.InstanceID, http.MethodDelete, "/smartdns/policies/"+policyID, "", requestID(), http.StatusNotFound)

	// Read-only REST token and personal access token cannot write or see policy write tools.
	testOperationRaw(t, client, apiURL, restRead.AccessToken, info.InstanceID, http.MethodPost, "/smartdns/policies", string(rawBody), requestID(), http.StatusForbidden)
	testOperationRaw(t, client, apiURL, restRead.AccessToken, info.InstanceID, http.MethodDelete, "/smartdns/policies/"+rawPolicyID, "", requestID(), http.StatusForbidden)
	readOnlyOps := testOperationRaw(t, client, apiURL, restRead.AccessToken, "", http.MethodGet, "/operations", "", "", http.StatusOK)
	require.Contains(t, readOnlyOps, "openflare_smartdns_policy_list")
	require.NotContains(t, readOnlyOps, "openflare_smartdns_policy_save")
	require.NotContains(t, readOnlyOps, "openflare_smartdns_policy_delete")

	pat := "at_smartdns_readonly_test_token"
	require.NoError(t, database.Create(&fixtures.AccessToken{
		UserID: 991, Name: "SmartDNS RO", TokenHash: cpidentity.HashToken(pat),
		MaskedToken: cpidentity.MaskTokenString(pat), IsAdmin: true,
	}).Error)
	patSession, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: mcpURL, HTTPClient: &http.Client{Transport: authorizationTransport{base: client.Transport, token: pat}}, DisableStandaloneSSE: true,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, patSession.Close()) })
	patTools, err := patSession.ListTools(ctx, nil)
	require.NoError(t, err)
	names := make([]string, 0, len(patTools.Tools))
	for _, tool := range patTools.Tools {
		names = append(names, tool.Name)
	}
	require.Contains(t, names, "openflare_smartdns_policy_list")
	require.NotContains(t, names, "openflare_smartdns_policy_save")
	require.NotContains(t, names, "openflare_smartdns_policy_delete")
	require.NotEmpty(t, automationcontract.Operations())
}
