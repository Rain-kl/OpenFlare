// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	ofnode "github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
)

func TestPerformancePolicyAssignmentAndResourceSync(t *testing.T) {
	engine, admin, cleanup := setupCoreChainTest(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	adminHeaders := adminAuthHeaders(admin.Token)
	type policyView struct {
		ID        uint
		IsDefault bool `json:"is_default"`
	}
	list := performJSONRequest(t, engine, http.MethodGet, apiPath("/performance-policies/"), nil, adminHeaders)
	var policies struct{ Policies []policyView }
	unmarshalAPIData(t, requireAPIOK(t, list).Data, &policies)
	var defaultID uint
	for _, policy := range policies.Policies {
		if policy.IsDefault {
			require.Zero(t, defaultID, "only one policy can be the default")
			defaultID = policy.ID
		}
	}
	require.NotZero(t, defaultID)
	defaultPath := apiPath(fmt.Sprintf("/performance-policies/%d", defaultID))

	first, err := ofnode.CreateNode(ctx, ofnode.Input{Name: "first-edge"})
	require.NoError(t, err)
	second, err := ofnode.CreateNode(ctx, ofnode.Input{Name: "second-edge"})
	require.NoError(t, err)
	third, err := ofnode.CreateNode(ctx, ofnode.Input{Name: "third-edge"})
	require.NoError(t, err)
	create := apiPath("/performance-policies/")
	newPolicy := performJSONRequest(t, engine, http.MethodPost, create, map[string]any{
		"name": "High performance",
		"settings": map[string]any{
			"threads":               4,
			"cache_max_object_mib":  256,
			"ofc_disk_capacity_mib": 512,
		},
	}, adminHeaders)
	require.Equal(t, http.StatusOK, newPolicy.Code, newPolicy.Body.String())
	var policy policyView
	unmarshalAPIData(t, requireAPIOK(t, newPolicy).Data, &policy)
	require.NotZero(t, policy.ID)
	require.False(t, policy.IsDefault)

	assign := apiPath(fmt.Sprintf("/performance-policies/%d/assign", policy.ID))
	assigned := performJSONRequest(t, engine, http.MethodPost, assign,
		map[string]any{"node_ids": []string{first.NodeID, second.NodeID}}, adminHeaders)
	require.Equal(t, http.StatusOK, assigned.Code, assigned.Body.String())

	heartbeat := func(token string) protocol.ConfigResource {
		t.Helper()
		record := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/nodes/heartbeat", protocol.NodePayload{
			SchemaVersion: protocol.EdgeSchemaVersion, AccessLogBatches: []protocol.AccessLogBatch{},
			Engine: "pingora", ContractVersion: edgeconfig.ContractVersion,
			ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "192.0.2.1", Version: "test",
		}, map[string]string{"X-Agent-Token": token})
		require.Equal(t, http.StatusOK, record.Code, record.Body.String())
		var response struct{ Config protocol.ConfigManifest }
		unmarshalAPIData(t, requireAPIOK(t, record).Data, &response)
		require.Equal(t, protocol.EdgeConfigSyncVersion, response.Config.Version)
		resource := response.Config.Resources["performance.v1"]
		digest := sha256.Sum256([]byte(resource.InlineJSON))
		require.Equal(t, hex.EncodeToString(digest[:]), resource.SHA256)
		return resource
	}
	target := heartbeat(first.AccessToken)
	require.Contains(t, target.InlineJSON, `"threads":4`)
	require.Contains(t, target.InlineJSON, `"ofc_disk_capacity_mib":512`)
	require.Contains(t, target.InlineJSON, `"cache_max_object_mib":256`)
	require.NotContains(t, target.InlineJSON, `"cache_capacity_mib"`)
	require.Contains(t, target.InlineJSON, `"ofc_peer_port":19943`)
	require.NotContains(t, target.InlineJSON, "cache_disk_capacity_mib")
	require.Equal(t, target.SHA256, heartbeat(second.AccessToken).SHA256)
	unassigned := heartbeat(third.AccessToken)
	require.Contains(t, unassigned.InlineJSON, `"threads_auto":true`)
	require.Contains(t, unassigned.InlineJSON, `"ofc_disk_capacity_mib":500`)
	require.NotContains(t, unassigned.InlineJSON, `"cache_capacity_mib"`)
	require.Contains(t, target.InlineJSON, `"threads_auto":false`)
	pull := "/api/v1/agent/config/pull?" + url.Values{
		"key": {"performance.v1"}, "sha256": {target.SHA256},
	}.Encode()
	ok := performJSONRequest(t, engine, http.MethodGet, pull, nil, map[string]string{"X-Agent-Token": first.AccessToken})
	require.Equal(t, http.StatusOK, ok.Code)
	require.Equal(t, target.InlineJSON, ok.Body.String())
	stale := performJSONRequest(t, engine, http.MethodGet, pull, nil, map[string]string{"X-Agent-Token": third.AccessToken})
	require.Equal(t, http.StatusConflict, stale.Code)

	attemptAssignDefault := performJSONRequest(t, engine, http.MethodPost, defaultPath+"/assign",
		map[string]any{"node_ids": []string{first.NodeID}}, adminHeaders)
	require.Equal(t, http.StatusConflict, attemptAssignDefault.Code)
	attemptDeleteDefault := performJSONRequest(t, engine, http.MethodPost, defaultPath+"/delete", nil, adminHeaders)
	require.Equal(t, http.StatusConflict, attemptDeleteDefault.Code)
	require.Equal(t, target.SHA256, heartbeat(first.AccessToken).SHA256)

	updated := performJSONRequest(t, engine, http.MethodPost, defaultPath+"/update",
		map[string]any{"name": "Default", "settings": map[string]any{"threads_auto": true, "read_timeout": 21}}, adminHeaders)
	var defaultPolicy policyView
	unmarshalAPIData(t, requireAPIOK(t, updated).Data, &defaultPolicy)
	require.Equal(t, defaultID, defaultPolicy.ID)
	require.True(t, defaultPolicy.IsDefault)
	inherited := heartbeat(third.AccessToken)
	require.NotEqual(t, unassigned.SHA256, inherited.SHA256)
	require.Contains(t, inherited.InlineJSON, `"read_timeout":21`)
	require.Equal(t, target.SHA256, heartbeat(first.AccessToken).SHA256)

	bootstrap, err := ofnode.GetBootstrapToken(ctx)
	require.NoError(t, err)
	registered := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/nodes/register", protocol.NodePayload{
		SchemaVersion: protocol.EdgeSchemaVersion, AccessLogBatches: []protocol.AccessLogBatch{},
		Name: "new-edge", Engine: "pingora", ContractVersion: edgeconfig.ContractVersion,
		ConfigSyncVersion: protocol.EdgeConfigSyncVersion, Version: "test",
	}, map[string]string{"X-Agent-Token": bootstrap.DiscoveryToken})
	var enrolled protocol.RegisterNodeResponse
	unmarshalAPIData(t, requireAPIOK(t, registered).Data, &enrolled)
	require.NotEmpty(t, enrolled.AccessToken)
	require.Equal(t, inherited.SHA256, heartbeat(enrolled.AccessToken).SHA256)

	cleared := performJSONRequest(t, engine, http.MethodPost, assign,
		map[string]any{"node_ids": []string{second.NodeID}}, adminHeaders)
	require.Equal(t, http.StatusOK, cleared.Code, cleared.Body.String())
	require.Equal(t, inherited.SHA256, heartbeat(first.AccessToken).SHA256)
	require.Equal(t, target.SHA256, heartbeat(second.AccessToken).SHA256)

	deleted := performJSONRequest(t, engine, http.MethodPost,
		apiPath(fmt.Sprintf("/performance-policies/%d/delete", policy.ID)), nil, adminHeaders)
	require.Equal(t, http.StatusOK, deleted.Code, deleted.Body.String())
	require.Equal(t, inherited.SHA256, heartbeat(second.AccessToken).SHA256)
}

func TestSitePerformancePolicySnapshotDeliveryAndRollback(t *testing.T) {
	engine, admin, cleanup := setupCoreChainTest(t)
	t.Cleanup(cleanup)
	ctx := context.Background()

	adminHeaders := adminAuthHeaders(admin.Token)
	node, err := ofnode.CreateNode(ctx, ofnode.Input{Name: "site-perf-edge"})
	require.NoError(t, err)
	nodeHeaders := map[string]string{"X-Agent-Token": node.AccessToken}

	origin := fixtures.Origin{Name: "Site Perf Origin", Address: "127.0.0.1"}
	require.NoError(t, db.DB(ctx).Create(&origin).Error)
	zone := fixtures.Zone{Domain: "perf.example.com"}
	require.NoError(t, db.DB(ctx).Create(&zone).Error)
	var domainIDs []uint
	for _, host := range []string{"a.perf.example.com", "b.perf.example.com"} {
		d := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: host}
		require.NoError(t, db.DB(ctx).Create(&d).Error)
		domainIDs = append(domainIDs, d.ID)
	}

	createSite := func(name string, domainID uint) uint {
		t.Helper()
		rec := performJSONRequest(t, engine, http.MethodPost, apiPath("/proxy-routes/"), map[string]any{
			"site_name":       name,
			"zone_domain_ids": []uint{domainID},
			"origin_id":       origin.ID,
			"origin_scheme":   "http",
			"origin_port":     "8080",
			"enabled":         true,
		}, adminHeaders)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		data := unmarshalAPIMap(t, requireAPIOK(t, rec).Data)
		return uint(data["id"].(float64))
	}
	siteA := createSite("site-a", domainIDs[0])
	siteB := createSite("site-b", domainIDs[1])

	pullSitesSnapshot := func() edgeconfig.Envelope {
		t.Helper()
		hb := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/nodes/heartbeat", protocol.NodePayload{
			SchemaVersion: protocol.EdgeSchemaVersion, AccessLogBatches: []protocol.AccessLogBatch{},
			Engine: "pingora", ContractVersion: edgeconfig.ContractVersion,
			ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "192.0.2.10", Version: "test",
		}, nodeHeaders)
		require.Equal(t, http.StatusOK, hb.Code, hb.Body.String())
		var manifest struct{ Config protocol.ConfigManifest }
		unmarshalAPIData(t, requireAPIOK(t, hb).Data, &manifest)
		res := manifest.Config.Resources["sites.v1"]
		pullURL := "/api/v1/agent/config/pull?" + url.Values{"key": {"sites.v1"}, "sha256": {res.SHA256}}.Encode()
		pulled := performJSONRequest(t, engine, http.MethodGet, pullURL, nil, nodeHeaders)
		require.Equal(t, http.StatusOK, pulled.Code, pulled.Body.String())
		var env edgeconfig.Envelope
		require.NoError(t, json.Unmarshal(pulled.Body.Bytes(), &env))
		return env
	}

	require.NoError(t, publication.RefreshSiteSnapshot(ctx))
	env := pullSitesSnapshot()
	var doc edgeconfig.Document
	require.NoError(t, json.Unmarshal(env.Snapshot, &doc))
	require.Len(t, doc.Routes, 2)

	created := performJSONRequest(t, engine, http.MethodPost, apiPath("/site-performance-policies/"), map[string]any{
		"name": "Site Override",
		"settings": map[string]any{
			"max_retries":               2,
			"read_timeout":              0,
			"cache_distributed_enabled": false,
			"gzip_enabled":              false,
		},
	}, adminHeaders)
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	var policy struct {
		ID       uint           `json:"id"`
		Settings map[string]any `json:"settings"`
	}
	unmarshalAPIData(t, requireAPIOK(t, created).Data, &policy)
	require.NotZero(t, policy.ID)
	require.Equal(t, map[string]any{
		"max_retries":               float64(2),
		"read_timeout":              float64(0),
		"cache_distributed_enabled": false,
		"gzip_enabled":              false,
	}, policy.Settings)

	// Invalid batch must roll back completely without modifying siteA or siteB.
	badAssign := performJSONRequest(t, engine, http.MethodPost, apiPath("/site-performance-policies/assign"), map[string]any{
		"policy_id": policy.ID,
		"site_ids":  []uint{siteA, 999999},
	}, adminHeaders)
	require.Equal(t, http.StatusBadRequest, badAssign.Code, badAssign.Body.String())

	// Assign only siteA; siteB must continue inheriting node policy.
	assignA := performJSONRequest(t, engine, http.MethodPost, apiPath("/site-performance-policies/assign"), map[string]any{
		"policy_id": policy.ID,
		"site_ids":  []uint{siteA},
	}, adminHeaders)
	require.Equal(t, http.StatusOK, assignA.Code, assignA.Body.String())

	require.NoError(t, publication.RefreshSiteSnapshot(ctx))
	env = pullSitesSnapshot()
	require.Contains(t, env.RequiredCapabilities, "site-performance-v1")
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v2")

	doc = edgeconfig.Document{}
	require.NoError(t, json.Unmarshal(env.Snapshot, &doc))
	require.Len(t, doc.Routes, 2)
	for _, r := range doc.Routes {
		if r.ID == siteA {
			require.JSONEq(t, `{"cache_distributed_enabled":false,"gzip_enabled":false,"max_retries":2,"read_timeout":0}`, string(r.Performance))
		} else {
			require.Equal(t, siteB, r.ID)
			require.Empty(t, r.Performance)
		}
	}

	// Updating the policy with rules requires both site-performance-v1 and site-performance-v2.
	withRules := performJSONRequest(t, engine, http.MethodPost, apiPath(fmt.Sprintf("/site-performance-policies/%d/update", policy.ID)), map[string]any{
		"name": "Site Override Streaming",
		"settings": map[string]any{
			"rules": []map[string]any{
				{
					"phase":    "request",
					"match":    map[string]any{"method": "POST", "path_prefix": "/v1/"},
					"settings": map[string]any{"response_header_timeout": 180, "write_timeout": 60},
				},
				{
					"phase":    "response",
					"match":    map[string]any{"content_type": "text/event-stream"},
					"settings": map[string]any{"gzip_enabled": false, "cache_no_store": true, "flush_immediately": true, "response_body_timeout": 90},
				},
			},
		},
	}, adminHeaders)
	require.Equal(t, http.StatusOK, withRules.Code, withRules.Body.String())

	require.NoError(t, publication.RefreshSiteSnapshot(ctx))
	env = pullSitesSnapshot()
	require.Contains(t, env.RequiredCapabilities, "site-performance-v1")
	require.Contains(t, env.RequiredCapabilities, "site-performance-v2")

	// Updating the policy back to rule-less overrides drops site-performance-v2 while keeping site-performance-v1.
	updated := performJSONRequest(t, engine, http.MethodPost, apiPath(fmt.Sprintf("/site-performance-policies/%d/update", policy.ID)), map[string]any{
		"name": "Site Override Updated",
		"settings": map[string]any{
			"upstream_alpn": "h2h1",
		},
	}, adminHeaders)
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())

	require.NoError(t, publication.RefreshSiteSnapshot(ctx))
	env = pullSitesSnapshot()
	require.Contains(t, env.RequiredCapabilities, "site-performance-v1")
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v2")
	var latest edgeconfig.Document
	require.NoError(t, json.Unmarshal(env.Snapshot, &latest))
	require.Len(t, latest.Routes, 2)
	for _, r := range latest.Routes {
		if r.ID == siteA {
			require.JSONEq(t, `{"upstream_alpn":"h2h1"}`, string(r.Performance))
		} else {
			require.Equal(t, siteB, r.ID)
			require.Empty(t, r.Performance)
		}
	}

	// Unbinding siteA with policy_id 0 removes site-performance capabilities from sites.v1.
	unbindA := performJSONRequest(t, engine, http.MethodPost, apiPath("/site-performance-policies/assign"), map[string]any{
		"policy_id": 0,
		"site_ids":  []uint{siteA},
	}, adminHeaders)
	require.Equal(t, http.StatusOK, unbindA.Code, unbindA.Body.String())

	require.NoError(t, publication.RefreshSiteSnapshot(ctx))
	env = pullSitesSnapshot()
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v1")
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v2")
}
