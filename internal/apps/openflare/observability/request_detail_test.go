// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"errors"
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
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRequestDetailRequiresLiveAdminAndDurableAudit(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		user := identity.User{ID: idgen.NextUint64ID(), Username: "detail-test", Nickname: "detail-test", Email: "detail@example.test", IsActive: true, IsAdmin: true}
		require.NoError(t, identity.CreateUser(ctx, &user))
		store, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		now := time.Now().UTC().Truncate(time.Microsecond)
		require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, now, now))
		row := m.NodeAccessLog{ID: 17, LoggedAt: now, NodeID: "edge", RequestID: strings.Repeat("b", 32), Host: "site.test", WAFAction: "blocked", DetailState: "collected",
			SiteRouteID: 51, SiteReleaseSequence: 4, SitePayloadChecksum: strings.Repeat("c", 64)}
		require.NoError(t, store.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{row}))
		cookieVal := "sid=SECRET_COOKIE"
		body := `{"password":"SECRET_BODY","payload":"' OR 1=1--"}`
		detail := m.RequestDetail{AccessLogID: row.ID, LoggedAt: now, NodeID: row.NodeID, RequestID: row.RequestID, SiteRouteID: row.SiteRouteID, SiteReleaseSequence: row.SiteReleaseSequence, SitePayloadChecksum: row.SitePayloadChecksum,
			ExpiresAtUnixUs: now.Add(time.Hour).UnixMicro(), Projection: m.RequestProjection{Query: "token=SECRET_QUERY", Headers: []m.ProjectedHeader{{Name: "cookie", Value: &cookieVal}}, BodyState: "projected", Body: &body}.Canonical()}
		require.NoError(t, store.AccessLogs.BatchInsertRequestDetails(ctx, []m.RequestDetail{detail}))
		var stored string
		require.NoError(t, conn.Raw("SELECT detail_json FROM of_request_details WHERE access_log_id = ?", row.ID).Scan(&stored).Error)
		require.True(t, strings.HasPrefix(stored, "enc:v1:"))
		require.NotContains(t, stored, "SECRET_COOKIE")
		require.NotContains(t, stored, "SECRET_BODY")
		require.NotContains(t, stored, "SECRET_QUERY")
		r := testhelper.NewTestGinEngine(func(c *gin.Context) { oauth.SetToContext(c, oauth.UserObjKey, &user) })
		r.GET("/api/v1/d/access-logs/:request_id/detail", GetRequestDetailHandler)
		get := func(id string, expected int) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/d/access-logs/"+id+"/detail", nil)
			req.Header.Set("Authorization", "PRIVATE")
			r.ServeHTTP(rec, req)
			require.Equal(t, expected, rec.Code)
			require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
			if expected == http.StatusOK {
				require.Contains(t, rec.Body.String(), "SECRET_COOKIE")
				require.Contains(t, rec.Body.String(), "SECRET_BODY")
				require.Contains(t, rec.Body.String(), "SECRET_QUERY")
			} else {
				require.NotContains(t, rec.Body.String(), "SECRET_BODY")
			}
		}
		get("invalid", http.StatusBadRequest)
		get(row.RequestID, http.StatusOK)
		get(strings.Repeat("d", 32), http.StatusNotFound)
		var audit []m.UserAccessLog
		require.NoError(t, conn.Where("user_id = ?", user.ID).Order("id").Find(&audit).Error)
		require.Len(t, audit, 2)
		require.EqualValues(t, http.StatusOK, audit[0].Status)
		require.EqualValues(t, http.StatusNotFound, audit[1].Status)
		require.Contains(t, audit[0].Path, row.RequestID)
		require.Equal(t, "{}", audit[0].Headers)
		require.Empty(t, audit[0].UserAgent)
		hooks := conn.Callback().Create()
		const hook = "test:audit-unavailable"
		require.NoError(t, hooks.Before("gorm:create").Register(hook, func(tx *gorm.DB) {
			if tx.Statement.Table == (m.UserAccessLog{}).TableName() {
				_ = tx.AddError(errors.New("simulated audit outage"))
			}
		}))
		get(row.RequestID, http.StatusServiceUnavailable)
		require.NoError(t, hooks.Remove(hook))
		require.NoError(t, identity.UpdateUserActive(ctx, user.ID, false))
		// The session snapshot still says admin; the current identity is inactive.
		get(row.RequestID, http.StatusNotFound)
	})
}
