// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAgentAuthTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&fixtures.OpenFlareNode{},
		&model.SystemConfig{},
		&fixtures.User{},
	))

	db.SetDB(sqliteDB)
	tokenCache.reset()
	resetMeshSnapshotCache()

	return func() {
		db.SetDB(nil)
		tokenCache.reset()
		resetMeshSnapshotCache()
	}
}

func TestAuthenticateAccessToken(t *testing.T) {
	cleanup := setupAgentAuthTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()
	require.NoError(t, db.DB(ctx).Create(&fixtures.OpenFlareNode{
		NodeID:      "node-auth-1",
		Name:        "edge",
		AccessToken: "valid-agent-token",
		Status:      nodeStatusOnline,
		LastSeenAt:  &now,
		NodeType:    "edge_node",
	}).Error)

	t.Run("valid token", func(t *testing.T) {
		node, err := AuthenticateAccessToken(ctx, "valid-agent-token")
		require.NoError(t, err)
		assert.Equal(t, "node-auth-1", node.NodeID)
	})

	t.Run("cached token", func(t *testing.T) {
		originalLoader := tokenCache.loadNodeByToken
		t.Cleanup(func() {
			tokenCache.loadNodeByToken = originalLoader
		})
		tokenCache.loadNodeByToken = func(context.Context, string) (*cpnode.OpenFlareNode, error) {
			t.Fatal("db should not be queried for cached token")
			return nil, nil
		}
		node, err := AuthenticateAccessToken(ctx, "valid-agent-token")
		require.NoError(t, err)
		assert.Equal(t, "node-auth-1", node.NodeID)
	})

	t.Run("missing token", func(t *testing.T) {
		_, err := AuthenticateAccessToken(ctx, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), errMissingAgentToken)
	})

	t.Run("invalid token", func(t *testing.T) {
		_, err := AuthenticateAccessToken(ctx, "invalid-token")
		require.Error(t, err)
	})
}

func TestAgentAuthMiddleware(t *testing.T) {
	cleanup := setupAgentAuthTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()
	require.NoError(t, db.DB(ctx).Create(&fixtures.OpenFlareNode{
		NodeID:      "node-mw-1",
		Name:        "edge",
		AccessToken: "middleware-token",
		Status:      nodeStatusOnline,
		LastSeenAt:  &now,
		NodeType:    "edge_node",
	}).Error)

	router := testhelper.NewTestGinEngine()
	router.GET("/protected", Auth(), func(c *gin.Context) {
		node, ok := NodeFromContext(c)
		if !ok {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, response.OK(gin.H{"node_id": node.NodeID}))
	})

	t.Run("authorized request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set(agentTokenHeader, "middleware-token")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusOK, resp.Code)
		var apiResp response.Any
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &apiResp))
		assert.Empty(t, apiResp.ErrorMsg)
	})

	t.Run("unauthorized request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set(agentTokenHeader, "bad-token")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusUnauthorized, resp.Code)
	})
}

func TestAgentRegisterAuthMiddleware(t *testing.T) {
	cleanup := setupAgentAuthTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()
	require.NoError(t, db.DB(ctx).Create(&fixtures.OpenFlareNode{
		NodeID:      "node-register-1",
		Name:        "edge",
		AccessToken: "existing-node-token",
		Status:      nodeStatusOnline,
		LastSeenAt:  &now,
		NodeType:    "edge_node",
	}).Error)
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyAgentDiscoveryToken, "discovery-token"))

	router := testhelper.NewTestGinEngine()
	router.POST("/register", RegisterAuth(), func(c *gin.Context) {
		if node, ok := NodeFromContext(c); ok {
			c.JSON(http.StatusOK, response.OK(gin.H{"mode": "node", "node_id": node.NodeID}))
			return
		}
		if _, ok := c.Get("discovery_enabled"); ok {
			c.JSON(http.StatusOK, response.OK(gin.H{"mode": "discovery"}))
			return
		}
		c.Status(http.StatusInternalServerError)
	})

	t.Run("existing node token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/register", nil)
		req.Header.Set(agentTokenHeader, "existing-node-token")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusOK, resp.Code)
		var apiResp response.Any
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &apiResp))
		data, ok := apiResp.Data.(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "node", data["mode"])
	})

	t.Run("discovery token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/register", nil)
		req.Header.Set(agentTokenHeader, "discovery-token")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusOK, resp.Code)
		var apiResp response.Any
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &apiResp))
		data, ok := apiResp.Data.(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "discovery", data["mode"])
	})
}
