// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package option

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupOptionRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/d/status", GetStatusHandler)
	router.GET("/d/option", ListOptionsHandler)
	router.POST("/d/option/update", UpdateOptionHandler)
	router.POST("/d/option/update-batch", UpdateOptionsBatchHandler)
	router.POST("/d/option/geoip/lookup", LookupGeoIPHandler)
	return router
}

func doOptionJSON(t *testing.T, router *gin.Engine, method, target string, payload any) (*httptest.ResponseRecorder, string) {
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

func TestOptionHandlersValidationAndDBSanitization(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	ctx := t.Context()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.AuthSource{}))
	router := setupOptionRouter()

	// Protected configuration keys map to 400 Bad Request.
	rec, msg := doOptionJSON(t, router, http.MethodPost, "/d/option/update", OpenFlareOption{
		Key:   model.ConfigKeyLogDatabase,
		Value: "postgres",
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, protectedConfigKeyMessage, msg)

	// Empty batch rejects with 400.
	rec, _ = doOptionJSON(t, router, http.MethodPost, "/d/option/update-batch", optionBatchPayload{})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Uptime Kuma batch uses existing DB secret password and validates retry nonnegative integer.
	rec, msg = doOptionJSON(t, router, http.MethodPost, "/d/option/update-batch", optionBatchPayload{
		Options: []OpenFlareOption{
			{Key: model.ConfigKeyUptimeKumaURL, Value: "https://status.example.com"},
			{Key: model.ConfigKeyUptimeKumaUsername, Value: "admin"},
			{Key: model.ConfigKeyUptimeKumaRetry, Value: "-1"},
		},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, msg, model.ConfigKeyUptimeKumaRetry)

	rec, msg = doOptionJSON(t, router, http.MethodPost, "/d/option/update-batch", optionBatchPayload{
		Options: []OpenFlareOption{
			{Key: model.ConfigKeyUptimeKumaURL, Value: "https://status.example.com"},
			{Key: model.ConfigKeyUptimeKumaUsername, Value: "admin"},
			{Key: model.ConfigKeyUptimeKumaRetry, Value: "2"},
			{Key: model.ConfigKeyUptimeKumaTimeout, Value: "30"},
			{Key: model.ConfigKeyUptimeKumaEnabled, Value: "true"},
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, msg)

	// GeoIP lookup validation maps invalid provider and IP to 400.
	rec, msg = doOptionJSON(t, router, http.MethodPost, "/d/option/geoip/lookup", geoIPLookupRequest{Provider: "bogus", IP: "8.8.8.8"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, errGeoIPProvider, msg)

	rec, msg = doOptionJSON(t, router, http.MethodPost, "/d/option/geoip/lookup", geoIPLookupRequest{Provider: "disabled", IP: "not-an-ip"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, errGeoIPIPInvalid, msg)

	// DB errors sanitize internal details on admin endpoints while status endpoint stays resilient.
	sqlDB, err := db.DB(ctx).DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	rec, msg = doOptionJSON(t, router, http.MethodGet, "/d/option", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errOptionOperationFail, msg)

	rec, _ = doOptionJSON(t, router, http.MethodGet, "/d/status", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
}
