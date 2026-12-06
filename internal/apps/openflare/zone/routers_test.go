// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package zone

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupZoneRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/d/zones", ListHandler)
	router.POST("/d/zones", CreateHandler)
	router.GET("/d/zones/:id/overview", GetOverviewHandler)
	router.GET("/d/zones/:id/stats", GetStatsHandler)
	router.POST("/d/zones/:id/update", UpdateHandler)
	router.POST("/d/zones/:id/delete", DeleteHandler)
	router.POST("/d/zones/:id/domains", CreateDomainHandler)
	router.POST("/d/zones/:id/domains/:domainId/update", UpdateDomainHandler)
	router.POST("/d/zones/:id/domains/:domainId/delete", DeleteDomainHandler)
	return router
}

func doZoneJSON(t *testing.T, router *gin.Engine, method, target string, payload any) (*httptest.ResponseRecorder, string) {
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

func TestZoneHandlersErrorMappingAndDBSanitization(t *testing.T) {
	ctx := setupZoneDB(t)
	router := setupZoneRouter()

	rec, msg := doZoneJSON(t, router, http.MethodPost, "/d/zones", Input{Domain: "*.example.com"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, errZoneRootInvalid, msg)

	rec, _ = doZoneJSON(t, router, http.MethodPost, "/d/zones", Input{Domain: "example.com"})
	require.Equal(t, http.StatusOK, rec.Code)

	rec, msg = doZoneJSON(t, router, http.MethodPost, "/d/zones", Input{Domain: "example.com"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errDomainExists, msg)

	z1, err := Create(ctx, Input{Domain: "second.com"})
	require.NoError(t, err)
	rec, msg = doZoneJSON(t, router, http.MethodPost, fmt.Sprintf("/d/zones/%d/update", z1.ID), Input{Domain: "example.com"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errDomainExists, msg)

	missingCertID := uint(9999)
	rec, msg = doZoneJSON(t, router, http.MethodPost, fmt.Sprintf("/d/zones/%d/domains", z1.ID), DomainInput{Domain: "app.second.com", CertID: &missingCertID})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, errCertificateNotFound, msg)

	dom, err := CreateDomain(ctx, z1.ID, DomainInput{Domain: "app.second.com"})
	require.NoError(t, err)

	rec, msg = doZoneJSON(t, router, http.MethodPost, fmt.Sprintf("/d/zones/%d/delete", z1.ID), nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errZoneHasDomains, msg)

	routeID := uint(7)
	dom.ProxyRouteID = &routeID
	require.NoError(t, cpsite.SaveZoneDomain(ctx, dom))
	rec, msg = doZoneJSON(t, router, http.MethodPost, fmt.Sprintf("/d/zones/%d/domains/%d/delete", z1.ID, dom.ID), nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errDomainBoundToRoute, msg)

	rec, msg = doZoneJSON(t, router, http.MethodGet, fmt.Sprintf("/d/zones/%d/stats?range=1h", z1.ID), nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, errStatsRangeInvalid, msg)

	sqlDB, err := db.DB(ctx).DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	rec, msg = doZoneJSON(t, router, http.MethodGet, "/d/zones", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errZoneOperationFailed, msg)

	rec, msg = doZoneJSON(t, router, http.MethodPost, fmt.Sprintf("/d/zones/%d/domains/%d/update", z1.ID, dom.ID), DomainInput{Domain: "api.second.com", CertID: &missingCertID})
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errZoneOperationFailed, msg)
}
