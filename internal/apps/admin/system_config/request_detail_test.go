// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package system_config

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRequestDetailPolicy(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		const capture = model.ConfigKeyRequestDetailCaptureEnabled
		const days = model.ConfigKeyRequestDetailRetentionDays
		require.Zero(t, settings.RequestDetailRetention(ctx))
		user := identity.User{ID: idgen.NextUint64ID(), Username: "detail-policy", Nickname: "detail-policy", Email: "policy@example.test", IsActive: true, IsAdmin: true}
		require.NoError(t, identity.CreateUser(ctx, &user))
		token := true
		router := testhelper.NewTestGinEngine(func(c *gin.Context) {
			oauth.SetToContext(c, oauth.UserObjKey, &user)
			oauth.SetToContext(c, oauth.TokenAuthKey, token)
		})
		router.PUT("/settings/:key", UpdateSystemConfig)
		save := func(key, value string, status int) {
			t.Helper()
			rec := httptest.NewRecorder()
			body := fmt.Sprintf(`{"value":%q,"visibility":1,"description":"detail test"}`, value)
			req := httptest.NewRequest(http.MethodPut, "/settings/"+key, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, status, rec.Code, rec.Body.String())
		}
		save(capture, "true", http.StatusForbidden)
		const engine = model.ConfigKeyIntelligenceEngineEnabled
		save(engine, "false", http.StatusForbidden)
		token = false
		save(engine, "on", http.StatusBadRequest)
		save(engine, "false", http.StatusOK)
		save(capture, "1", http.StatusBadRequest)
		save(capture, "true", http.StatusOK)
		require.Equal(t, 72*time.Hour, settings.RequestDetailRetention(ctx))
		for _, v := range []string{"-1", "0", "31", "1.5", " 1", "03", "+1"} {
			save(days, v, http.StatusBadRequest)
		}
		for _, n := range []int{1, 30} {
			save(days, fmt.Sprint(n), http.StatusOK)
			require.Equal(t, time.Duration(n)*24*time.Hour, settings.RequestDetailRetention(ctx))
		}
		for _, key := range []string{capture, days, engine} {
			var row model.SystemConfig
			require.NoError(t, conn.Where("key = ?", key).First(&row).Error)
			require.Equal(t, model.ConfigVisibilityHidden, row.Visibility)
			require.Equal(t, "business", row.Type)
			require.Error(t, createSystemConfig(ctx, CreateSystemConfigRequest{Key: key}))
		}
		save(capture, "false", http.StatusOK)
		require.Zero(t, settings.RequestDetailRetention(ctx))
		save(capture, "true", http.StatusOK)
		require.NoError(t, conn.Where("key = ?", days).Delete(&model.SystemConfig{}).Error)
		require.Zero(t, settings.RequestDetailRetention(ctx))
		require.NoError(t, identity.UpdateUserActive(ctx, user.ID, false))
		save(capture, "true", http.StatusForbidden)
	})
}
