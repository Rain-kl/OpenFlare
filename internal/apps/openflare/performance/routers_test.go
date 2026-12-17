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
	router.GET("/d/site-performance-policies", SiteListHandler)
	router.POST("/d/site-performance-policies", SiteCreateHandler)
	router.POST("/d/site-performance-policies/:id/update", SiteUpdateHandler)
	router.POST("/d/site-performance-policies/assign", SiteAssignHandler)
	router.POST("/d/site-performance-policies/:id/delete", SiteDeleteHandler)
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

func TestSitePerformanceHandlersLifecycleAndAssignRollback(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	router := setupPerformanceRouter()

	routes := []fixtures.ProxyRoute{
		{SiteName: "alpha", OriginURL: "https://alpha.example.com", Enabled: true},
		{SiteName: "beta", OriginURL: "https://beta.example.com", Enabled: true},
		{SiteName: "gamma-disabled", OriginURL: "https://gamma.example.com", Enabled: false},
	}
	for i := range routes {
		require.NoError(t, conn.Create(&routes[i]).Error)
		if !routes[i].Enabled {
			require.NoError(t, conn.Model(&routes[i]).Update("enabled", false).Error)
		}
	}

	// Create keeps only explicit overrides including false and 0.
	rec, msg := doPerfJSON(t, router, http.MethodPost, "/d/site-performance-policies", map[string]any{
		"name": "Slow Origin",
		"settings": map[string]any{
			"max_retries":               2,
			"read_timeout":              0,
			"cache_distributed_enabled": false,
			"gzip_enabled":              false,
			"gzip_min_length":           0,
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, msg)
	var createdEnvelope struct {
		Data PolicyView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &createdEnvelope))
	policy := createdEnvelope.Data
	require.NotZero(t, policy.ID)
	require.Len(t, policy.Settings, 5)
	require.Equal(t, float64(2), policy.Settings["max_retries"])
	require.Equal(t, float64(0), policy.Settings["read_timeout"])
	require.Equal(t, false, policy.Settings["cache_distributed_enabled"])
	require.Equal(t, false, policy.Settings["gzip_enabled"])
	require.Equal(t, float64(0), policy.Settings["gzip_min_length"])

	// Node-only settings and invalid rules are rejected.
	rec, _ = doPerfJSON(t, router, http.MethodPost, "/d/site-performance-policies", map[string]any{
		"name":     "Bad Node Key",
		"settings": map[string]any{"threads": 2},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec, _ = doPerfJSON(t, router, http.MethodPost, "/d/site-performance-policies", map[string]any{
		"name": "Bad Response Setting",
		"settings": map[string]any{
			"rules": []map[string]any{{
				"phase":    "response",
				"match":    map[string]any{"content_type": "text/event-stream"},
				"settings": map[string]any{"response_header_timeout": 180},
			}},
		},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Update performs a full replacement of sparse overrides and rules.
	rec, msg = doPerfJSON(t, router, http.MethodPost, fmt.Sprintf("/d/site-performance-policies/%d/update", policy.ID), map[string]any{
		"name": "LLM Streaming",
		"settings": map[string]any{
			"upstream_alpn": "h2h1",
			"rules": []map[string]any{
				{
					"phase":    "request",
					"match":    map[string]any{"method": "POST", "path_prefix": "/v1/"},
					"settings": map[string]any{"response_header_timeout": 180, "write_timeout": 60},
				},
				{
					"phase":    "response",
					"match":    map[string]any{"content_type": "TEXT/EVENT-STREAM"},
					"settings": map[string]any{"gzip_enabled": false, "cache_no_store": true, "flush_immediately": true, "response_body_timeout": 90},
				},
			},
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, msg)
	var updatedEnvelope struct {
		Data PolicyView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &updatedEnvelope))
	encodedUpdated, err := json.Marshal(updatedEnvelope.Data.Settings)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"upstream_alpn": "h2h1",
		"rules": [
			{"phase":"request","match":{"method":"POST","path_prefix":"/v1/"},"settings":{"response_header_timeout":180,"write_timeout":60}},
			{"phase":"response","match":{"content_type":"text/event-stream"},"settings":{"gzip_enabled":false,"cache_no_store":true,"flush_immediately":true,"response_body_timeout":90}}
		]
	}`, string(encodedUpdated))

	// Batch assign modifies only the selected sites.
	rec, msg = doPerfJSON(t, router, http.MethodPost, "/d/site-performance-policies/assign", map[string]any{
		"policy_id": policy.ID,
		"site_ids":  []uint{routes[0].ID, routes[1].ID},
	})
	require.Equal(t, http.StatusOK, rec.Code, msg)

	// Invalid assignments roll back the entire batch without partial updates.
	for _, invalid := range []struct {
		payload map[string]any
		status  int
	}{
		{map[string]any{"policy_id": 99999, "site_ids": []uint{routes[2].ID}}, http.StatusNotFound},
		{map[string]any{"policy_id": policy.ID, "site_ids": []uint{routes[2].ID, 99999}}, http.StatusBadRequest},
		{map[string]any{"policy_id": policy.ID, "site_ids": []uint{routes[2].ID, routes[2].ID}}, http.StatusBadRequest},
		{map[string]any{"policy_id": policy.ID, "site_ids": []uint{}}, http.StatusBadRequest},
	} {
		rec, _ = doPerfJSON(t, router, http.MethodPost, "/d/site-performance-policies/assign", invalid.payload)
		assert.Equal(t, invalid.status, rec.Code)
	}

	listAssignments := func() map[uint]uint {
		rec, msg := doPerfJSON(t, router, http.MethodGet, "/d/site-performance-policies", nil)
		require.Equal(t, http.StatusOK, rec.Code, msg)
		var listEnv struct {
			Data SitePolicyList `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listEnv))
		require.Len(t, listEnv.Data.Parameters, 16)
		require.Len(t, listEnv.Data.RuleParameters, 23)
		require.Len(t, listEnv.Data.ResponseParameters, 7)
		require.Len(t, listEnv.Data.Sites, 3)
		out := make(map[uint]uint, len(listEnv.Data.Sites))
		for _, item := range listEnv.Data.Sites {
			out[item.ID] = item.PolicyID
		}
		return out
	}

	got := listAssignments()
	assert.Equal(t, policy.ID, got[routes[0].ID])
	assert.Equal(t, policy.ID, got[routes[1].ID])
	assert.Equal(t, uint(0), got[routes[2].ID])

	// policy_id 0 unbinds only the selected sites.
	rec, msg = doPerfJSON(t, router, http.MethodPost, "/d/site-performance-policies/assign", map[string]any{
		"policy_id": 0,
		"site_ids":  []uint{routes[0].ID},
	})
	require.Equal(t, http.StatusOK, rec.Code, msg)
	got = listAssignments()
	assert.Equal(t, uint(0), got[routes[0].ID])
	assert.Equal(t, policy.ID, got[routes[1].ID])

	// Deleting a policy unbinds remaining sites back to 0.
	rec, msg = doPerfJSON(t, router, http.MethodPost, fmt.Sprintf("/d/site-performance-policies/%d/delete", policy.ID), nil)
	require.Equal(t, http.StatusOK, rec.Code, msg)
	got = listAssignments()
	assert.Equal(t, uint(0), got[routes[1].ID])
}
