// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAdminMiddlewareTest(t *testing.T) (*gin.Engine, *gorm.DB, func()) {
	t.Helper()

	dbConn, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, dbConn.AutoMigrate(&fixtures.User{}, &fixtures.AccessToken{}))
	db.SetDB(dbConn)

	sessionCookieName := "test_admin_middleware_session"
	if config.Config.App.SessionCookieName != "" {
		sessionCookieName = config.Config.App.SessionCookieName
	}
	store := cookie.NewStore([]byte("test_admin_middleware_session_secret"))
	store.Options(oauth.GetSessionOptions(3600))
	engine := testhelper.NewTestGinEngine(sessions.Sessions(sessionCookieName, store))
	protected := engine.Group("/protected", openFlareAdminMiddlewares()...)
	protected.GET("", func(c *gin.Context) {
		c.JSON(http.StatusOK, response.OK(gin.H{"ok": true}))
	})

	cleanup := func() {
		db.SetDB(nil)
	}

	return engine, dbConn, cleanup
}

func seedUser(t *testing.T, _ *gorm.DB, username string, isAdmin bool) *identity.User {
	t.Helper()

	user := &identity.User{
		ID:       idgen.NextUint64ID(),
		Username: username,
		Nickname: username,
		Email:    username + "@openflare.test",
		IsActive: true,
		IsAdmin:  isAdmin,
	}
	require.NoError(t, identity.CreateUser(context.Background(), user))
	return user
}

func seedAccessToken(t *testing.T, _ *gorm.DB, user *identity.User, isAdmin bool) string {
	t.Helper()

	token, err := identity.GenerateTokenString()
	require.NoError(t, err)
	require.NoError(t, identity.CreateAccessToken(context.Background(), &identity.AccessToken{
		UserID:      user.ID,
		Name:        user.Username + "-token",
		TokenHash:   identity.HashToken(token),
		MaskedToken: identity.MaskTokenString(token),
		IsAdmin:     isAdmin,
	}))
	return token
}

func decodeResponse(t *testing.T, rec *httptest.ResponseRecorder) response.Any {
	t.Helper()

	var resp response.Any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

func TestRequestDetailRejectsAdminToken(t *testing.T) {
	engine, conn, cleanup := setupAdminMiddlewareTest(t)
	defer cleanup()
	registerOpenFlareConsoleRoutes(engine.Group("/api/v1"))
	account := seedUser(t, conn, "detail-admin", true)
	token := seedAccessToken(t, conn, account, true)
	for _, path := range []string{"/api/v1/d/access-logs/0123456789abcdef0123456789abcdef/detail", "/api/v1/d/access-logs/requests", "/api/v1/d/access-logs/ip-profiles", "/api/v1/d/access-logs/ip-profiles/stats", "/api/v1/d/access-logs/intelligence", "/api/v1/d/access-logs/intelligence/trend", "/api/v1/d/access-logs/intelligence/replay"} {
		method := http.MethodGet
		if path == "/api/v1/d/access-logs/intelligence/replay" {
			method = http.MethodPost
		}
		for _, c := range []struct {
			token  string
			status int
		}{{"", http.StatusUnauthorized}, {token, http.StatusForbidden}} {
			req := httptest.NewRequest(method, path, nil)
			req.Header.Set("X-Access-Token", c.token)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, c.status, rec.Code)
		}
	}
}

func TestAdminRequiredUnauthenticated(t *testing.T) {
	engine, _, cleanup := setupAdminMiddlewareTest(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	engine.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	resp := decodeResponse(t, rec)
	assert.NotEmpty(t, resp.ErrorMsg)
}

func TestAdminRequiredNonAdminToken(t *testing.T) {
	engine, dbConn, cleanup := setupAdminMiddlewareTest(t)
	defer cleanup()

	user := seedUser(t, dbConn, "regular", false)
	token := seedAccessToken(t, dbConn, user, false)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("X-Access-Token", token)
	engine.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
	resp := decodeResponse(t, rec)
	assert.Equal(t, admin.TokenAdminRequired, resp.ErrorMsg)
}

func TestAdminRequiredAdminWithoutTokenAdmin(t *testing.T) {
	engine, dbConn, cleanup := setupAdminMiddlewareTest(t)
	defer cleanup()

	user := seedUser(t, dbConn, "admin-no-token-admin", true)
	token := seedAccessToken(t, dbConn, user, false)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("X-Access-Token", token)
	engine.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
	resp := decodeResponse(t, rec)
	assert.Equal(t, admin.TokenAdminRequired, resp.ErrorMsg)
}

func TestAdminRequiredAdminWithTokenAdmin(t *testing.T) {
	engine, dbConn, cleanup := setupAdminMiddlewareTest(t)
	defer cleanup()

	user := seedUser(t, dbConn, "admin", true)
	token := seedAccessToken(t, dbConn, user, true)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("X-Access-Token", token)
	engine.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	resp := decodeResponse(t, rec)
	assert.Empty(t, resp.ErrorMsg)
}
