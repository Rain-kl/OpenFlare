// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package integration

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	"github.com/Rain-kl/OpenFlare/internal/apps/cap"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type statusPayload struct {
	Version       string `json:"version"`
	ServerAddress string `json:"server_address"`
}

func setupAuthOptionIntegration(t *testing.T) (*gorm.DB, *gin.Engine) {
	t.Helper()

	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)

	require.NoError(t, dbConn.Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeyCapLoginEnabled).
		Update("value", "false").Error)
	require.NoError(t, settings.InvalidateSystemConfigCache(context.Background(), model.ConfigKeyCapLoginEnabled))
	cap.InvalidateRuntimeSettings()
	t.Cleanup(cap.ResetRuntimeSettingsForTest)

	oldCookieName := config.Config.App.SessionCookieName
	oldSecret := config.Config.App.SessionSecret
	oldDomain := config.Config.App.SessionDomain
	oldSecure := config.Config.App.SessionSecure
	oldHTTPOnly := config.Config.App.SessionHTTPOnly
	t.Cleanup(func() {
		config.Config.App.SessionCookieName = oldCookieName
		config.Config.App.SessionSecret = oldSecret
		config.Config.App.SessionDomain = oldDomain
		config.Config.App.SessionSecure = oldSecure
		config.Config.App.SessionHTTPOnly = oldHTTPOnly
	})

	config.Config.App.SessionCookieName = "test_openflare_session"
	config.Config.App.SessionSecret = "test_openflare_session_secret"
	config.Config.App.SessionDomain = ""
	config.Config.App.SessionSecure = false
	config.Config.App.SessionHTTPOnly = true

	store := cookie.NewStore([]byte(config.Config.App.SessionSecret))
	store.Options(oauth.GetSessionOptions(3600))
	r := testhelper.NewTestGinEngine(sessions.Sessions(config.Config.App.SessionCookieName, store))
	mountOpenFlareTestRoutes(r)

	return dbConn, r
}

func seedUser(t *testing.T, _ *gorm.DB, username, password string, isAdmin bool) *identity.User {
	t.Helper()

	user := &identity.User{
		ID:       idgen.NextUint64ID(),
		Username: username,
		Nickname: username,
		Email:    username + "@openflare.test",
		IsActive: true,
		IsAdmin:  isAdmin,
	}
	require.NoError(t, user.SetEncryptedPassword(password))
	require.NoError(t, identity.CreateUser(context.Background(), user))
	return user
}

func seedUserWithAccessToken(t *testing.T, dbConn *gorm.DB, username, password string, isAdmin bool) string {
	t.Helper()

	user := seedUser(t, dbConn, username, password, isAdmin)

	token, err := identity.GenerateTokenString()
	require.NoError(t, err)

	tokenRecord := identity.AccessToken{
		UserID:      user.ID,
		Name:        username + "-integration-token",
		TokenHash:   identity.HashToken(token),
		MaskedToken: identity.MaskTokenString(token),
		IsAdmin:     isAdmin,
	}
	require.NoError(t, identity.CreateAccessToken(context.Background(), &tokenRecord))
	return token
}

func TestGETStatusReturnsSuccessEnvelope(t *testing.T) {
	_, r := setupAuthOptionIntegration(t)

	w := performJSONRequest(t, r, http.MethodGet, apiPath("/status"), nil, nil)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := requireAPIOK(t, w)

	var status statusPayload
	unmarshalAPIData(t, resp.Data, &status)
	assert.NotEmpty(t, status.Version)
}

func TestGETOptionRequiresAdminAuth(t *testing.T) {
	dbConn, r := setupAuthOptionIntegration(t)
	commonToken := seedUserWithAccessToken(t, dbConn, "commonuser", "password123", false)
	adminToken := seedUserWithAccessToken(t, dbConn, "adminuser", "password123", true)

	t.Run("unauthenticated", func(t *testing.T) {
		w := performJSONRequest(t, r, http.MethodGet, apiPath("/option/"), nil, nil)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		resp := decodeAPIResponse(t, w)
		assert.NotEmpty(t, resp.ErrorMsg)
	})

	t.Run("non-admin user forbidden", func(t *testing.T) {
		w := performJSONRequest(t, r, http.MethodGet, apiPath("/option/"), nil, adminAuthHeaders(commonToken))
		assert.Equal(t, http.StatusNotFound, w.Code)
		resp := decodeAPIResponse(t, w)
		assert.Equal(t, admin.TokenAdminRequired, resp.ErrorMsg)
	})

	t.Run("admin user allowed", func(t *testing.T) {
		w := performJSONRequest(t, r, http.MethodGet, apiPath("/option/"), nil, adminAuthHeaders(adminToken))
		assert.Equal(t, http.StatusOK, w.Code)
		requireAPIOK(t, w)
	})
}

func TestPOSTOptionUpdateRejectsInvalidParams(t *testing.T) {
	dbConn, r := setupAuthOptionIntegration(t)
	adminToken := seedUserWithAccessToken(t, dbConn, "adminuser", "password123", true)

	req := httptest.NewRequest(http.MethodPost, apiPath("/option/update"), bytes.NewReader([]byte("{invalid")))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Access-Token", adminToken)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.NotEmpty(t, resp.ErrorMsg)
}

func TestGETNodesWithAccessToken(t *testing.T) {
	dbConn, r := setupAuthOptionIntegration(t)
	require.NoError(t, dbConn.AutoMigrate(&fixtures.OpenFlareNode{}))
	adminToken := seedUserWithAccessToken(t, dbConn, "admin", "password123", true)

	w := performJSONRequest(t, r, http.MethodGet, apiPath("/nodes/"), nil, adminAuthHeaders(adminToken))

	assert.Equal(t, http.StatusOK, w.Code)
	requireAPIOK(t, w)
}

func TestOptionUpdatePersistsAndReflectsInStatus(t *testing.T) {
	dbConn, r := setupAuthOptionIntegration(t)
	adminToken := seedUserWithAccessToken(t, dbConn, "admin", "password123", true)

	updateResp := performJSONRequest(t, r, http.MethodPost, apiPath("/option/update"), map[string]string{
		"key":   model.ConfigKeyServerAddress,
		"value": "https://hotreload.openflare.test",
	}, adminAuthHeaders(adminToken))
	assert.Equal(t, http.StatusOK, updateResp.Code)
	requireAPIOK(t, updateResp)

	statusAfter := getStatusServerAddress(t, r, nil)
	assert.Equal(t, "https://hotreload.openflare.test", statusAfter)

	// 验证已持久化到 SystemConfig
	ctx := context.Background()
	saved, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyServerAddress)
	require.NoError(t, err)
	assert.Equal(t, "https://hotreload.openflare.test", saved.Value)
}

func getStatusServerAddress(t *testing.T, r http.Handler, headers map[string]string) string {
	t.Helper()

	w := performJSONRequest(t, r, http.MethodGet, apiPath("/status"), nil, headers)
	require.Equal(t, http.StatusOK, w.Code)
	resp := requireAPIOK(t, w)

	var status statusPayload
	unmarshalAPIData(t, resp.Data, &status)
	return status.ServerAddress
}
