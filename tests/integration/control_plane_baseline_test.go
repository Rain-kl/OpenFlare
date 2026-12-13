// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package integration

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestControlPlaneDualDBBaseline(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		previousSecret := config.Config.App.SessionSecret
		config.Config.App.SessionSecret = "dual-db-baseline-session-secret"
		bootstrap.RegisterSecurityDomainEvents()
		agent.ResetAuthCacheForTest()
		t.Cleanup(func() {
			config.Config.App.SessionSecret = previousSecret
			agent.ResetAuthCacheForTest()
		})

		seed, err := seedAdminWithAccessToken(database)
		require.NoError(t, err)

		engine := testhelper.NewTestGinEngine()
		mountOpenFlareTestRoutes(engine)

		ctx := context.Background()
		adminHeaders := adminAuthHeaders(seed.Token)

		originRec := performJSONRequest(t, engine, http.MethodPost, apiPath("/origins/"), map[string]any{
			"name":    "DualDB Origin",
			"address": "origin.dualdb.internal",
		}, adminHeaders)
		require.Equal(t, http.StatusOK, originRec.Code, originRec.Body.String())
		originID := uint(unmarshalAPIMap(t, requireAPIOK(t, originRec).Data)["id"].(float64))

		zone := fixtures.Zone{Domain: "dualdb.example.com"}
		require.NoError(t, database.Create(&zone).Error)
		zoneDomain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: "site.dualdb.example.com"}
		require.NoError(t, database.Create(&zoneDomain).Error)

		routeRec := performJSONRequest(t, engine, http.MethodPost, apiPath("/proxy-routes/"), map[string]any{
			"site_name":       "dualdb-site",
			"zone_domain_ids": []uint{zoneDomain.ID},
			"origin_id":       originID,
			"origin_scheme":   "http",
			"origin_port":     "8080",
			"enabled":         true,
		}, adminHeaders)
		require.Equal(t, http.StatusOK, routeRec.Code, routeRec.Body.String())

		require.NoError(t, publication.RefreshSiteSnapshot(ctx))
		active, err := publication.ActiveSiteRelease(ctx, "pingora")
		require.NoError(t, err)
		require.Contains(t, active.SnapshotJSON, "site.dualdb.example.com")

		nodeRec := performJSONRequest(t, engine, http.MethodPost, apiPath("/nodes/"), map[string]any{
			"name": "dualdb-edge-1",
			"ip":   "10.20.0.1",
		}, adminHeaders)
		require.Equal(t, http.StatusOK, nodeRec.Code, nodeRec.Body.String())
		nodeData := unmarshalAPIMap(t, requireAPIOK(t, nodeRec).Data)
		nodePublicID, _ := nodeData["node_id"].(string)
		agentToken, _ := nodeData["access_token"].(string)
		require.NotEmpty(t, nodePublicID)
		require.NotEmpty(t, agentToken)

		agentHeaders := map[string]string{"X-Agent-Token": agentToken}
		hbRec := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/nodes/heartbeat", protocol.NodePayload{
			SchemaVersion: protocol.EdgeSchemaVersion, AccessLogBatches: []protocol.AccessLogBatch{},
			Engine:            "pingora",
			ContractVersion:   edgeconfig.ContractVersion,
			ConfigSyncVersion: protocol.EdgeConfigSyncVersion,
			Version:           "test-edge",
		}, agentHeaders)
		require.Equal(t, http.StatusOK, hbRec.Code, hbRec.Body.String())

		var hbResp struct {
			Config protocol.ConfigManifest `json:"config"`
		}
		unmarshalAPIData(t, requireAPIOK(t, hbRec).Data, &hbResp)
		sitesRes, hasSites := hbResp.Config.Resources["sites.v1"]
		require.True(t, hasSites)
		assert.Equal(t, active.Version, sitesRes.Revision)
		assert.Equal(t, active.Checksum, sitesRes.SHA256)
		_, hasPerf := hbResp.Config.Resources["performance.v1"]
		assert.True(t, hasPerf)

		pullURL := "/api/v1/agent/config/pull?" + url.Values{
			"key":    {"sites.v1"},
			"sha256": {sitesRes.SHA256},
		}.Encode()
		pullRec := performJSONRequest(t, engine, http.MethodGet, pullURL, nil, agentHeaders)
		require.Equal(t, http.StatusOK, pullRec.Code, pullRec.Body.String())
		assert.Contains(t, pullRec.Body.String(), "site.dualdb.example.com")

		applyRec := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/apply-logs", map[string]any{
			"version":               active.Version,
			"result":                "success",
			"message":               "applied",
			"checksum":              active.Checksum,
			"engine":                "pingora",
			"release_sequence":      active.ReleaseSequence,
			"payload_checksum":      active.PayloadChecksum,
			"main_config_checksum":  "main-sum",
			"route_config_checksum": "route-sum",
			"support_file_count":    0,
		}, agentHeaders)
		require.Equal(t, http.StatusOK, applyRec.Code, applyRec.Body.String())

		nodesRec := performJSONRequest(t, engine, http.MethodGet, apiPath("/nodes/"), nil, adminHeaders)
		require.Equal(t, http.StatusOK, nodesRec.Code, nodesRec.Body.String())
		nodes := unmarshalAPISlice(t, requireAPIOK(t, nodesRec).Data)
		require.Len(t, nodes, 1)
		nodeView := nodes[0].(map[string]any)
		assert.Equal(t, active.Version, nodeView["current_version"])
		assert.Equal(t, "success", nodeView["latest_apply_result"])
	})
}
