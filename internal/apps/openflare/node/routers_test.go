// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newNodeTestRouter() http.Handler {
	r := testhelper.NewTestGinEngine()
	r.Use(func(c *gin.Context) {
		oauth.SetToContext(c, oauth.UserObjKey, &identity.User{ID: 42})
		c.Next()
	})
	r.GET("/nodes", ListNodesHandler)
	r.POST("/nodes", CreateNodeHandler)
	r.GET("/nodes/:id", GetNodeHandler)
	return r
}

func doNodeRequest(router http.Handler, method, path string, payload any) *httptest.ResponseRecorder {
	var body bytes.Buffer
	if payload != nil {
		_ = json.NewEncoder(&body).Encode(payload)
	}
	req := httptest.NewRequest(method, path, &body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestNodeHandlerErrorMappingAndDBSanitization(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	router := newNodeTestRouter()

	badCreate := doNodeRequest(router, http.MethodPost, "/nodes", Input{Name: "   "})
	assert.Equal(t, http.StatusBadRequest, badCreate.Code, badCreate.Body.String())
	assert.Contains(t, badCreate.Body.String(), errNodeNameRequired)

	missing := doNodeRequest(router, http.MethodGet, "/nodes/9999", nil)
	assert.Equal(t, http.StatusNotFound, missing.Code, missing.Body.String())
	assert.Contains(t, missing.Body.String(), errNodeNotFound)

	created := doNodeRequest(router, http.MethodPost, "/nodes", Input{
		Name: "edge-router-test", IP: "203.0.113.11", NodeType: "edge_node",
	})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	var createdEnv struct {
		Data View `json:"data"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createdEnv))
	require.NotZero(t, createdEnv.Data.ID)
	assert.Equal(t, uint64(42), createdEnv.Data.OwnerUserID)

	// Disabled DB must surface as sanitized 500, never as a 404/400 leak.
	db.SetDB(nil)
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{method: http.MethodGet, path: "/nodes"},
		{method: http.MethodGet, path: "/nodes/1"},
		{method: http.MethodPost, path: "/nodes", body: Input{Name: "x", IP: "203.0.113.12", NodeType: "edge_node"}},
	} {
		rec := doNodeRequest(router, tc.method, tc.path, tc.body)
		assert.Equal(t, http.StatusInternalServerError, rec.Code, tc.path)
		assert.Contains(t, rec.Body.String(), errNodeOperationFailed)
		assert.NotContains(t, rec.Body.String(), "database")
	}
}
