// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package origin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupOriginRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/d/origins", GetOrigins)
	router.GET("/d/origins/:id", GetOrigin)
	router.POST("/d/origins", CreateOriginHandler)
	router.POST("/d/origins/:id/update", UpdateOriginHandler)
	router.POST("/d/origins/:id/delete", DeleteOriginHandler)
	return router
}

func doOriginJSON(t *testing.T, router *gin.Engine, method, target string, payload any) (*httptest.ResponseRecorder, string) {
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

func TestUpdateAndDeleteOriginWithReferencedRoutesAndHTTPErrors(t *testing.T) {
	cleanup := setupOriginTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.ProxyRoute{}, &fixtures.ZoneDomain{}))

	router := setupOriginRouter()

	primary, err := CreateOrigin(ctx, Input{Name: "Primary", Address: "origin-1.internal"})
	require.NoError(t, err)
	secondary, err := CreateOrigin(ctx, Input{Name: "Secondary", Address: "origin-2.internal"})
	require.NoError(t, err)

	route := &fixtures.ProxyRoute{
		SiteName:  "site-a",
		OriginID:  &primary.ID,
		OriginURL: "https://origin-1.internal:8443/api",
		Upstreams: `["https://origin-1.internal:8443/api","https://backup.internal:8443/api"]`,
		Enabled:   true,
	}
	require.NoError(t, db.DB(ctx).Create(route).Error)

	// Referenced origin cannot be deleted and maps to 409 Conflict.
	rec, msg := doOriginJSON(t, router, http.MethodPost, fmt.Sprintf("/d/origins/%d/delete", primary.ID), nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errOriginDeleteReferenced, msg)

	// Updating address cascades cleanly to linked ProxyRoute OriginURL + first upstream.
	updated, err := UpdateOrigin(ctx, primary.ID, Input{Name: "Primary", Address: "2001:db8::10"})
	require.NoError(t, err)
	assert.Equal(t, "2001:db8::10", updated.Address)

	var stored fixtures.ProxyRoute
	require.NoError(t, db.DB(ctx).First(&stored, route.ID).Error)
	assert.Equal(t, "https://[2001:db8::10]:8443/api", stored.OriginURL)
	assert.Equal(t, `["https://[2001:db8::10]:8443/api","https://backup.internal:8443/api"]`, stored.Upstreams)

	// Duplicate address maps to 409 Conflict; invalid address maps to 400 Bad Request; missing ID maps to 404.
	rec, msg = doOriginJSON(t, router, http.MethodPost, "/d/origins", Input{Address: "origin-2.internal"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errOriginAddressExists, msg)

	rec, msg = doOriginJSON(t, router, http.MethodPost, fmt.Sprintf("/d/origins/%d/update", secondary.ID), Input{Address: "https://bad-scheme"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, errOriginAddressInvalid, msg)

	rec, msg = doOriginJSON(t, router, http.MethodGet, "/d/origins/99999", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, errOriginNotFound, msg)

	// DB errors sanitize internal details and return 500.
	sqlDB, err := db.DB(ctx).DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	rec, msg = doOriginJSON(t, router, http.MethodGet, "/d/origins", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errOriginOperationFailed, msg)
}
