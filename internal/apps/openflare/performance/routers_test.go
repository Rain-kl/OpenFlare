// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package performance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPerformanceTestDB(t *testing.T) func() {
	t.Helper()
	conn, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, conn.AutoMigrate(&model.OpenFlarePerformancePolicy{}, &model.OpenFlareNode{}))
	db.SetDB(conn)
	return func() {
		db.SetDB(nil)
	}
}

func setupPerformanceRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/d/performance-policies", ListHandler)
	router.POST("/d/performance-policies", CreateHandler)
	router.POST("/d/performance-policies/:id/update", UpdateHandler)
	router.POST("/d/performance-policies/:id/assign", AssignHandler)
	router.POST("/d/performance-policies/:id/delete", DeleteHandler)
	return router
}

func doPerfJSON(t *testing.T, router *gin.Engine, method, target string, payload any) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var body *bytes.Reader
	if payload == nil {
		body = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		body = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var envelope struct {
		ErrorMsg string `json:"error_msg"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	return rec, envelope.ErrorMsg
}

func TestPerformanceHandlersLifecycleAndValidation(t *testing.T) {
	cleanup := setupPerformanceTestDB(t)
	defer cleanup()
	router := setupPerformanceRouter()
	conn := db.DB(t.Context())

	defaultPreset := model.DefaultPerformancePolicyKey
	defaultPolicy := &model.OpenFlarePerformancePolicy{
		Name:         "Default",
		PresetKey:    &defaultPreset,
		SettingsJSON: `{}`,
	}
	require.NoError(t, conn.Create(defaultPolicy).Error)
	node := &model.OpenFlareNode{
		NodeID:   "edge-1",
		Name:     "Edge 1",
		Status:   "online",
		Engine:   "pingora",
		NodeType: "edge_node",
	}
	require.NoError(t, conn.Create(node).Error)

	rec, msg := doPerfJSON(t, router, http.MethodPost, "/d/performance-policies", map[string]any{
		"name":     "Custom High Throughput",
		"settings": map[string]any{},
	})
	require.Equal(t, http.StatusOK, rec.Code, msg)

	var customPolicy model.OpenFlarePerformancePolicy
	require.NoError(t, conn.Where("name = ?", "Custom High Throughput").First(&customPolicy).Error)

	// Invalid ID rejects via httpx.IDParam.
	rec, _ = doPerfJSON(t, router, http.MethodPost, "/d/performance-policies/0/delete", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Default preset policy cannot be deleted or manually assigned.
	rec, msg = doPerfJSON(t, router, http.MethodPost, fmt.Sprintf("/d/performance-policies/%d/delete", defaultPolicy.ID), nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errDefaultPolicy, msg)

	// Assign node to custom policy, then delete policy via handler -> clears node assignment.
	rec, msg = doPerfJSON(t, router, http.MethodPost, fmt.Sprintf("/d/performance-policies/%d/assign", customPolicy.ID), map[string]any{
		"node_ids": []string{node.NodeID},
	})
	require.Equal(t, http.StatusOK, rec.Code, msg)

	rec, msg = doPerfJSON(t, router, http.MethodPost, fmt.Sprintf("/d/performance-policies/%d/delete", customPolicy.ID), nil)
	require.Equal(t, http.StatusOK, rec.Code, msg)

	var refreshed model.OpenFlareNode
	require.NoError(t, conn.Where("node_id = ?", node.NodeID).First(&refreshed).Error)
	assert.Nil(t, refreshed.PerformancePolicyID)

	rec, msg = doPerfJSON(t, router, http.MethodPost, fmt.Sprintf("/d/performance-policies/%d/delete", customPolicy.ID), nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, errPolicyNotFound, msg)
}
