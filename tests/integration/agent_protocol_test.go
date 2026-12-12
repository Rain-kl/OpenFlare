// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	ofnode "github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupProtocolTestEnv(t *testing.T) (*gin.Engine, func()) {
	t.Helper()

	testdb.OpenMigratedSQLite(t)
	agent.ResetAuthCacheForTest()
	testhelper.SetupLogStoresForTest(t)

	engine := testhelper.NewTestGinEngine()
	mountOpenFlareTestRoutes(engine)

	cleanup := func() {
		agent.ResetAuthCacheForTest()
	}
	return engine, cleanup
}

func TestAgentFlaredProtocol(t *testing.T) {
	engine, cleanup := setupProtocolTestEnv(t)
	defer cleanup()

	ctx := context.Background()

	t.Run("create edge node and heartbeat with X-Agent-Token", func(t *testing.T) {
		edge, err := ofnode.CreateNode(ctx, ofnode.Input{
			Name: "edge-1",
			IP:   "10.0.0.1",
		})
		require.NoError(t, err)
		require.NotEmpty(t, edge.AccessToken)
		assert.Equal(t, "edge_node", edge.NodeType)

		rec := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/nodes/heartbeat", map[string]any{
			"name":                "edge-1",
			"ip":                  "203.0.113.10",
			"version":             "0.1.0",
			"engine":              "pingora",
			"contract_version":    edgeconfig.ContractVersion,
			"config_sync_version": protocol.EdgeConfigSyncVersion,
			"schema_version":      protocol.EdgeSchemaVersion,
			"access_log_batches":  []any{},
		}, map[string]string{
			"X-Agent-Token": edge.AccessToken,
		})
		assert.Equal(t, http.StatusOK, rec.Code)

		resp := requireAPIOK(t, rec)
		data := unmarshalAPIMap(t, resp.Data)
		assert.NotContains(t, data, "node")
		assert.EqualValues(t, protocol.EdgeSchemaVersion, data["schema_version"])
		assert.NotNil(t, data["agent_settings"])
		assert.NotNil(t, data["config"])
	})

	t.Run("retired reports and mixed uploads never renew the node", func(t *testing.T) {
		edge, err := ofnode.CreateNode(ctx, ofnode.Input{Name: "schema-edge", IP: "192.0.2.12"})
		require.NoError(t, err)
		before, err := cpnode.GetNodeByNodeID(ctx, edge.NodeID)
		require.NoError(t, err)
		headers := map[string]string{"X-Agent-Token": edge.AccessToken}
		for _, endpoint := range []string{"register", "heartbeat"} {
			for _, invalid := range []map[string]any{
				{"schema_version": 2}, {"schema_version": 4}, {"schema_version": nil},
				{"access_log_batches": nil},
				{"access_logs": []any{map[string]any{"path": "/one"}}},
				{"buffered": []any{map[string]any{"access_logs": []any{}}}},
			} {
				body := map[string]any{
					"schema_version": protocol.EdgeSchemaVersion, "access_log_batches": []any{},
					"version": "unaccepted", "engine": "pingora", "ip": "192.0.2.12",
					"contract_version": edgeconfig.ContractVersion, "config_sync_version": protocol.EdgeConfigSyncVersion,
				}
				for k, v := range invalid {
					if v == nil {
						delete(body, k)
					} else {
						body[k] = v
					}
				}
				rec := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/nodes/"+endpoint, body, headers)
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				require.NotContains(t, rec.Body.String(), "access_log_receipts")
				if _, versionMismatch := invalid["schema_version"]; versionMismatch {
					require.Contains(t, rec.Body.String(), "upgrade controller and Edge together")
				}
			}
		}
		stored, err := cpnode.GetNodeByNodeID(ctx, edge.NodeID)
		require.NoError(t, err)
		require.Equal(t, before.LastSeenAt, stored.LastSeenAt)
		require.Equal(t, before.Version, stored.Version)
	})

	t.Run("standalone Relay APIs were retired", func(t *testing.T) {
		for _, route := range engine.Routes() {
			require.False(t, strings.HasPrefix(route.Path, "/api/v1/relay/"), route.Path)
			require.False(t, strings.HasPrefix(route.Path, "/api/v1/d/tunnel-relays"), route.Path)
		}
	})

	t.Run("agent register with discovery token from options", func(t *testing.T) {
		bootstrap, err := ofnode.GetBootstrapToken(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, bootstrap.DiscoveryToken)

		rec := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/nodes/register", map[string]any{
			"name":                "discovered-edge",
			"ip":                  "203.0.113.30",
			"version":             "0.2.0",
			"engine":              "pingora",
			"contract_version":    edgeconfig.ContractVersion,
			"config_sync_version": protocol.EdgeConfigSyncVersion,
			"schema_version":      protocol.EdgeSchemaVersion,
			"access_log_batches":  []any{},
		}, map[string]string{
			"X-Agent-Token": bootstrap.DiscoveryToken,
		})
		assert.Equal(t, http.StatusOK, rec.Code)

		resp := requireAPIOK(t, rec)
		var registration protocol.RegisterNodeResponse
		unmarshalAPIData(t, resp.Data, &registration)
		assert.Equal(t, protocol.EdgeSchemaVersion, registration.SchemaVersion)
		assert.NotContains(t, unmarshalAPIMap(t, resp.Data), "access_token")
		assert.NotEmpty(t, registration.NodeID)
		assert.NotEmpty(t, registration.AccessToken)
		assert.Equal(t, "discovered-edge", registration.Name)

		stored, err := cpnode.GetNodeByNodeID(ctx, registration.NodeID)
		require.NoError(t, err)
		assert.Equal(t, "online", stored.Status)
		assert.Equal(t, registration.AccessToken, stored.AccessToken)
	})

	t.Run("POST agent apply-logs", func(t *testing.T) {
		edge, err := ofnode.CreateNode(ctx, ofnode.Input{
			Name: "edge-apply",
			IP:   "10.0.0.2",
		})
		require.NoError(t, err)

		require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
			Version: "20260618-001", Engine: "pingora", ReleaseSequence: 1, IsActive: true,
			PayloadChecksum: "digest-fixture",
		}).Error)

		rec := performJSONRequest(t, engine, http.MethodPost, "/api/v1/agent/apply-logs", map[string]any{
			"version":          "20260618-001",
			"result":           "success",
			"message":          "apply ok",
			"engine":           "pingora",
			"release_sequence": 1,
			"payload_checksum": "digest-fixture",
		}, map[string]string{
			"X-Agent-Token": edge.AccessToken,
		})
		assert.Equal(t, http.StatusOK, rec.Code)

		resp := requireAPIOK(t, rec)
		var applyLog fixtures.OpenFlareApplyLog
		unmarshalAPIData(t, resp.Data, &applyLog)
		assert.Equal(t, edge.NodeID, applyLog.NodeID)
		assert.Equal(t, "success", applyLog.Result)
		assert.Equal(t, "20260618-001", applyLog.Version)

		stored, err := cpnode.GetNodeByNodeID(ctx, edge.NodeID)
		require.NoError(t, err)
		assert.Equal(t, "online", stored.Status)
		assert.Equal(t, "20260618-001", stored.CurrentVersion)
	})

	t.Run("GET /api/geoip returns requester IP behind proxy and directly", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/geoip", nil)
		req.RemoteAddr = "172.27.0.1:54321"
		req.Header.Set("X-Forwarded-For", "82.22.26.203")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		resp := requireAPIOK(t, rec)
		data := unmarshalAPIMap(t, resp.Data)
		assert.Equal(t, "82.22.26.203", data["ip"])
	})

	t.Run("agent heartbeat never stores internal IP and falls back to 0.0.0.0", func(t *testing.T) {
		edge, err := ofnode.CreateNode(ctx, ofnode.Input{
			Name: "edge-internal-guard",
		})
		require.NoError(t, err)

		payloadBytes, err := json.Marshal(map[string]any{
			"name":                "edge-internal-guard",
			"ip":                  "172.27.0.1",
			"version":             "0.1.2",
			"engine":              "pingora",
			"contract_version":    edgeconfig.ContractVersion,
			"config_sync_version": protocol.EdgeConfigSyncVersion,
			"schema_version":      protocol.EdgeSchemaVersion,
			"access_log_batches":  []any{},
		})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/nodes/heartbeat", strings.NewReader(string(payloadBytes)))
		req.RemoteAddr = "172.27.0.1:54321"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Agent-Token", edge.AccessToken)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		requireAPIOK(t, rec)

		stored, err := cpnode.GetNodeByNodeID(ctx, edge.NodeID)
		require.NoError(t, err)
		assert.Equal(t, "0.0.0.0", stored.IP)
	})
}
