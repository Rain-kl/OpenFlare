// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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

	"github.com/Rain-kl/OpenFlare/internal/repository"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	ofnode "github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupProtocolTestEnv(t *testing.T) (*gin.Engine, func()) {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&model.User{},
		&model.OpenFlareNode{},
		&model.OpenFlarePerformancePolicy{},
		&model.SystemConfig{},
		&fixtures.OpenFlareApplyLog{},
		&model.OpenFlareNodeSystemProfile{},
		&model.OpenFlareHealthEvent{},
		&fixtures.ConfigVersion{},
		&model.Tunnel{},
		&model.TunnelConnector{},
		&model.TunnelAttachment{},
		&model.ComputeEdgeAttachment{},
		&model.TunnelService{},
		&model.Zone{},
		&model.ZoneDomain{},
		&model.ProxyRoute{},
	))
	db.SetDB(sqliteDB)
	agent.ResetAuthCacheForTest()
	testhelper.SetupLogStoresForTest(t)

	engine := testhelper.NewTestGinEngine()
	mountOpenFlareTestRoutes(engine)

	cleanup := func() {
		db.SetDB(nil)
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
		}, map[string]string{
			"X-Agent-Token": edge.AccessToken,
		})
		assert.Equal(t, http.StatusOK, rec.Code)

		resp := requireAPIOK(t, rec)
		data := unmarshalAPIMap(t, resp.Data)
		assert.NotNil(t, data["agent_settings"])
		assert.NotNil(t, data["config"])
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
		}, map[string]string{
			"X-Agent-Token": bootstrap.DiscoveryToken,
		})
		assert.Equal(t, http.StatusOK, rec.Code)

		resp := requireAPIOK(t, rec)
		var registration protocol.RegisterNodeResponse
		unmarshalAPIData(t, resp.Data, &registration)
		assert.NotEmpty(t, registration.NodeID)
		assert.NotEmpty(t, registration.AccessToken)
		assert.Equal(t, "discovered-edge", registration.Name)

		stored, err := repository.GetOpenFlareNodeByNodeID(ctx, registration.NodeID)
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

		stored, err := repository.GetOpenFlareNodeByNodeID(ctx, edge.NodeID)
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

		stored, err := repository.GetOpenFlareNodeByNodeID(ctx, edge.NodeID)
		require.NoError(t, err)
		assert.Equal(t, "0.0.0.0", stored.IP)
	})
}
