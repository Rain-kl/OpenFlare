// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func newTunnelPoolRouter() http.Handler {
	r := testhelper.NewTestGinEngine()
	r.GET("/pools", ListPoolsHandler)
	r.POST("/pools", CreatePoolHandler)
	r.GET("/pools/:id", GetPoolHandler)
	return r
}

func doTunnelRequest(router http.Handler, method, path string, payload any) *httptest.ResponseRecorder {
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

func TestTunnelAuthDistinguishesInvalidTokenFromDatabaseFailure(t *testing.T) {
	_, _ = setupTunnelTestDB(t)
	r := testhelper.NewTestGinEngine()
	r.GET("/agent", RelayAuth(), func(c *gin.Context) { c.Status(http.StatusOK) })

	invalid := httptest.NewRequest(http.MethodGet, "/agent", nil)
	invalid.Header.Set(protocol.HeaderRelayToken, "not-a-real-token")
	invalidW := httptest.NewRecorder()
	r.ServeHTTP(invalidW, invalid)
	assert.Equal(t, http.StatusUnauthorized, invalidW.Code, invalidW.Body.String())

	db.SetDB(nil)
	failure := httptest.NewRequest(http.MethodGet, "/agent", nil)
	failure.Header.Set(protocol.HeaderRelayToken, "not-a-real-token")
	failureW := httptest.NewRecorder()
	r.ServeHTTP(failureW, failure)
	assert.Equal(t, http.StatusInternalServerError, failureW.Code, failureW.Body.String())
	assert.Contains(t, failureW.Body.String(), errTunnelOperationFailed)
}

func TestTunnelPoolHandlerErrorMappingAndDBSanitization(t *testing.T) {
	_, _ = setupTunnelTestDB(t)
	router := newTunnelPoolRouter()

	invalid := doTunnelRequest(router, http.MethodPost, "/pools", PoolInput{PoolKey: "BAD KEY", Name: "bad"})
	assert.Equal(t, http.StatusBadRequest, invalid.Code, invalid.Body.String())
	assert.Contains(t, invalid.Body.String(), errPoolKeyInvalid)

	created := doTunnelRequest(router, http.MethodPost, "/pools", PoolInput{PoolKey: "edge-a", Name: "Edge A"})
	assert.Equal(t, http.StatusOK, created.Code, created.Body.String())

	duplicate := doTunnelRequest(router, http.MethodPost, "/pools", PoolInput{PoolKey: "edge-a", Name: "Edge A again"})
	assert.Equal(t, http.StatusConflict, duplicate.Code, duplicate.Body.String())
	assert.Contains(t, duplicate.Body.String(), errPoolKeyExists)

	missing := doTunnelRequest(router, http.MethodGet, "/pools/99999", nil)
	assert.Equal(t, http.StatusNotFound, missing.Code, missing.Body.String())

	db.SetDB(nil)
	failure := doTunnelRequest(router, http.MethodGet, "/pools", nil)
	assert.Equal(t, http.StatusInternalServerError, failure.Code, failure.Body.String())
	assert.Contains(t, failure.Body.String(), errTunnelOperationFailed)
	assert.NotContains(t, failure.Body.String(), "database")
}
