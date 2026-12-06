// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package performance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	cpperf "github.com/Rain-kl/OpenFlare/internal/controlplane/performance"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
	conn := testdb.OpenMigratedSQLite(t)
	router := setupPerformanceRouter()

	policies, _, err := cpperf.ListPolicies(t.Context())
	require.NoError(t, err)
	defaultIndex := slices.IndexFunc(policies, cpperf.Policy.IsDefault)
	require.NotEqual(t, -1, defaultIndex)
	defaultPolicy := policies[defaultIndex]
	node := &fixtures.OpenFlareNode{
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

	policies, _, err = cpperf.ListPolicies(t.Context())
	require.NoError(t, err)
	customIndex := slices.IndexFunc(policies, func(policy cpperf.Policy) bool {
		return policy.Name == "Custom High Throughput"
	})
	require.NotEqual(t, -1, customIndex)
	customPolicy := policies[customIndex]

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

	var refreshed fixtures.OpenFlareNode
	require.NoError(t, conn.Where("node_id = ?", node.NodeID).First(&refreshed).Error)
	assert.Nil(t, refreshed.PerformancePolicyID)

	rec, msg = doPerfJSON(t, router, http.MethodPost, fmt.Sprintf("/d/performance-policies/%d/delete", customPolicy.ID), nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, errPolicyNotFound, msg)
}
