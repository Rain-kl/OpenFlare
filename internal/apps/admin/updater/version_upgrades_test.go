// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package updater

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/upgrade"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminUpgradeNoticeAndHistoryEndpoints(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.1.0",
		Title:       "OpenFlare 4.1.0",
		IsApplied:   true,
		IsConfirmed: true,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:   "4.2.0",
		Title:     "OpenFlare 4.2.0",
		Summary:   "SmartDNS",
		IsApplied: true,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:   "4.3.0",
		Title:     "OpenFlare 4.3.0",
		Summary:   "Edge compute",
		IsApplied: true,
	}).Error)

	var currentUser *identity.User
	r := testhelper.NewTestGinEngine()
	r.Use(func(c *gin.Context) {
		if currentUser != nil {
			oauth.SetToContext(c, oauth.UserObjKey, currentUser)
		}
		c.Next()
	})
	group := r.Group("/api/v1/admin/update", admin.LoginAdminRequired())
	group.GET("/history", ListVersionUpgrades)
	group.GET("/pending-notice", GetPendingUpgradeNotices)
	group.POST("/confirm-notice", oauth.DisallowTokenAuth(), ConfirmUpgradeNotices)

	// Non-admin is rejected on all endpoints.
	currentUser = &identity.User{ID: 2, Username: "member", IsAdmin: false}
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/admin/update/history"},
		{http.MethodGet, "/api/v1/admin/update/pending-notice"},
		{http.MethodPost, "/api/v1/admin/update/confirm-notice"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	}

	// Admin receives SemVer-descending history.
	currentUser = &identity.User{ID: 1, Username: "admin", IsAdmin: true}
	historyRec := httptest.NewRecorder()
	r.ServeHTTP(historyRec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/update/history", nil))
	require.Equal(t, http.StatusOK, historyRec.Code)

	var historyPayload struct {
		Data upgrade.VersionUpgradesResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(historyRec.Body.Bytes(), &historyPayload))
	assert.Equal(t, "4.3.0", historyPayload.Data.CurrentVersion)
	require.Len(t, historyPayload.Data.Items, 3)
	assert.Equal(t, "4.3.0", historyPayload.Data.Items[0].Version)

	// Admin sees consolidated 4.1 -> 4.3 pending upgrade notices (4.2.0 and 4.3.0).
	pendingRec := httptest.NewRecorder()
	r.ServeHTTP(pendingRec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/update/pending-notice", nil))
	require.Equal(t, http.StatusOK, pendingRec.Code)

	var pendingPayload struct {
		Data upgrade.PendingNoticesResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(pendingRec.Body.Bytes(), &pendingPayload))
	assert.Equal(t, "4.1.0", pendingPayload.Data.FromVersion)
	assert.Equal(t, "4.3.0", pendingPayload.Data.CurrentVersion)
	require.Len(t, pendingPayload.Data.Notices, 2)

	// Empty selection fails with 400.
	badBody, _ := json.Marshal(upgrade.ConfirmNoticesRequest{Versions: []string{}})
	badRec := httptest.NewRecorder()
	r.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/update/confirm-notice", bytes.NewReader(badBody)))
	assert.Equal(t, http.StatusBadRequest, badRec.Code)

	// Confirming clears pending notices globally for admins.
	confirmBody, _ := json.Marshal(upgrade.ConfirmNoticesRequest{Versions: []string{"4.2.0", "4.3.0"}})
	confirmRec := httptest.NewRecorder()
	r.ServeHTTP(confirmRec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/update/confirm-notice", bytes.NewReader(confirmBody)))
	require.Equal(t, http.StatusOK, confirmRec.Code)

	afterRec := httptest.NewRecorder()
	r.ServeHTTP(afterRec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/update/pending-notice", nil))
	require.Equal(t, http.StatusOK, afterRec.Code)
	require.NoError(t, json.Unmarshal(afterRec.Body.Bytes(), &pendingPayload))
	assert.Empty(t, pendingPayload.Data.Notices)

	// Demo mode returns empty notices.
	prevDemo := config.Config.DemoMode
	config.Config.DemoMode = true
	t.Cleanup(func() { config.Config.DemoMode = prevDemo })

	demoRec := httptest.NewRecorder()
	r.ServeHTTP(demoRec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/update/pending-notice", nil))
	require.Equal(t, http.StatusOK, demoRec.Code)
	var demoEnvelope response.Any
	require.NoError(t, json.Unmarshal(demoRec.Body.Bytes(), &demoEnvelope))
}
