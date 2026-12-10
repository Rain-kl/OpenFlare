// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package user

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/upgrade"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mountVersionNoticeRoutes(r *gin.Engine) {
	group := r.Group("/api/v1/user/version-notices", oauth.LoginRequired(), oauth.DisallowTokenAuth())
	group.GET("/pending", GetPendingVersionNotices)
	group.POST("/confirm", ConfirmVersionNotices)
}

func TestVersionNoticeEndpoints(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	r := setupUserTestRouter(t)
	mountVersionNoticeRoutes(r)

	// Seed admin and standard user.
	require.NoError(t, dbConn.Exec(`INSERT INTO w_users (id, username, password, nickname, is_active, is_admin) VALUES (1, 'admin', 'password123', 'Admin', 1, 1)`).Error)
	require.NoError(t, dbConn.Exec(`INSERT INTO w_users (id, username, password, nickname, is_active, is_admin) VALUES (2, 'member', 'password123', 'Member', 1, 0)`).Error)

	// Seed versions 4.1 (confirmed) -> 4.2 (upgrade, admin) -> 4.3 (consent, all_users).
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.1.0",
		NoticeKind:  model.AppVersionNoticeUpgrade,
		NoticeScope: model.AppVersionScopeAdmin,
		IsApplied:   true,
		IsConfirmed: true,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.2.0",
		Title:       "OpenFlare 4.2.0",
		NoticeKind:  model.AppVersionNoticeUpgrade,
		NoticeScope: model.AppVersionScopeAdmin,
		IsApplied:   true,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:        "4.3.0",
		Title:          "Usage Guidelines",
		Summary:        "Updated usage notice.",
		NoticeKind:     model.AppVersionNoticeConsent,
		NoticeScope:    model.AppVersionScopeAllUsers,
		RequireConsent: true,
		IsApplied:      true,
	}).Error)

	// Unauthenticated request returns 401.
	unauthRec := performUserRequest(r, http.MethodGet, "/api/v1/user/version-notices/pending", nil, nil)
	assert.Equal(t, http.StatusUnauthorized, unauthRec.Code)

	// Login as standard member -> sees only all_users consent notice.
	memberLoginBody, _ := json.Marshal(loginRequest{Username: "member", Password: "password123"})
	memberLoginRec := performUserRequest(r, http.MethodPost, "/api/v1/user/login", memberLoginBody, nil)
	require.Equal(t, http.StatusOK, memberLoginRec.Code)
	memberCookies := memberLoginRec.Result().Cookies()

	memberPendingRec := performUserRequest(r, http.MethodGet, "/api/v1/user/version-notices/pending", nil, memberCookies)
	require.Equal(t, http.StatusOK, memberPendingRec.Code)
	var memberResp struct {
		Data upgrade.PendingNoticesResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(memberPendingRec.Body.Bytes(), &memberResp))
	require.Len(t, memberResp.Data.Notices, 1)
	assert.Equal(t, "4.3.0", memberResp.Data.Notices[0].Version)

	// Member cannot confirm admin-only notice 4.2.0 -> 403.
	forbiddenBody, _ := json.Marshal(upgrade.ConfirmNoticesRequest{Versions: []string{"4.2.0"}, Accepted: true})
	forbiddenRec := performUserRequest(r, http.MethodPost, "/api/v1/user/version-notices/confirm", forbiddenBody, memberCookies)
	assert.Equal(t, http.StatusForbidden, forbiddenRec.Code)

	// Member submitting consent without accepted=true -> 400.
	unacceptedBody, _ := json.Marshal(upgrade.ConfirmNoticesRequest{Versions: []string{"4.3.0"}, Accepted: false})
	unacceptedRec := performUserRequest(r, http.MethodPost, "/api/v1/user/version-notices/confirm", unacceptedBody, memberCookies)
	assert.Equal(t, http.StatusBadRequest, unacceptedRec.Code)

	// Login as admin -> sees both 4.2.0 (admin) and 4.3.0 (all_users) with from_version=4.1.0.
	adminLoginBody, _ := json.Marshal(loginRequest{Username: "admin", Password: "password123"})
	adminLoginRec := performUserRequest(r, http.MethodPost, "/api/v1/user/login", adminLoginBody, nil)
	require.Equal(t, http.StatusOK, adminLoginRec.Code)
	adminCookies := adminLoginRec.Result().Cookies()

	adminPendingRec := performUserRequest(r, http.MethodGet, "/api/v1/user/version-notices/pending", nil, adminCookies)
	require.Equal(t, http.StatusOK, adminPendingRec.Code)
	var adminResp struct {
		Data upgrade.PendingNoticesResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(adminPendingRec.Body.Bytes(), &adminResp))
	assert.Equal(t, "4.1.0", adminResp.Data.FromVersion)
	assert.Equal(t, "4.3.0", adminResp.Data.CurrentVersion)
	require.Len(t, adminResp.Data.Notices, 2)

	// Admin confirms both -> pending becomes empty.
	confirmBody, _ := json.Marshal(upgrade.ConfirmNoticesRequest{Versions: []string{"4.2.0", "4.3.0"}, Accepted: true})
	confirmRec := performUserRequest(r, http.MethodPost, "/api/v1/user/version-notices/confirm", confirmBody, adminCookies)
	require.Equal(t, http.StatusOK, confirmRec.Code)

	afterRec := performUserRequest(r, http.MethodGet, "/api/v1/user/version-notices/pending", nil, adminCookies)
	require.Equal(t, http.StatusOK, afterRec.Code)
	var afterResp struct {
		Data upgrade.PendingNoticesResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(afterRec.Body.Bytes(), &afterResp))
	assert.Empty(t, afterResp.Data.Notices)

	// Demo mode returns empty notices cleanly without mutating.
	prevDemo := config.Config.DemoMode
	config.Config.DemoMode = true
	t.Cleanup(func() { config.Config.DemoMode = prevDemo })

	demoRec := performUserRequest(r, http.MethodGet, "/api/v1/user/version-notices/pending", nil, adminCookies)
	require.Equal(t, http.StatusOK, demoRec.Code)
	var demoEnvelope response.Any
	require.NoError(t, json.Unmarshal(demoRec.Body.Bytes(), &demoEnvelope))
}
