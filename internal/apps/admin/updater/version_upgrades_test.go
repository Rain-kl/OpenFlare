// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package updater

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/upgrade"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListVersionUpgradesEndpoint(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.2.0",
		Title:       "OpenFlare 4.2.0",
		IsApplied:   true,
		IsConfirmed: true,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:   "4.3.0",
		Title:     "OpenFlare 4.3.0",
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
	r.GET("/api/v1/admin/update/history", admin.LoginAdminRequired(), ListVersionUpgrades)

	// Non-admin is rejected.
	currentUser = &identity.User{ID: 2, Username: "member", IsAdmin: false}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/update/history", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// Admin receives SemVer-descending history.
	currentUser = &identity.User{ID: 1, Username: "admin", IsAdmin: true}
	adminReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/update/history", nil)
	adminRec := httptest.NewRecorder()
	r.ServeHTTP(adminRec, adminReq)
	require.Equal(t, http.StatusOK, adminRec.Code)

	var payload struct {
		Data upgrade.VersionUpgradesResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(adminRec.Body.Bytes(), &payload))
	assert.Equal(t, "4.3.0", payload.Data.CurrentVersion)
	require.Len(t, payload.Data.Items, 2)
	assert.Equal(t, "4.3.0", payload.Data.Items[0].Version)
	assert.Equal(t, "4.2.0", payload.Data.Items[1].Version)
}
