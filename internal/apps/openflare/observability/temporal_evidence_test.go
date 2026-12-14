// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTemporalInvestigation(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		admin := identity.User{ID: idgen.NextUint64ID(), Username: "timeline", Nickname: "timeline", Email: "timeline@example.test", IsActive: true, IsAdmin: true}
		require.NoError(t, identity.CreateUser(ctx, &admin))
		st, err := logstore.Active(ctx)
		require.NoError(t, err)
		now := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute)
		id := strings.Repeat("a", 32)
		var rows []m.TemporalEvidence
		for i := 1; i <= 9; i++ {
			rows = append(rows, m.TemporalEvidence{
				EvidenceID: fmt.Sprintf("%064x", i), LoggedAt: now, StartedAtUnixUs: now.Add(-time.Second).UnixMicro(), AvailableAtUnixUs: now.Add(10 * time.Second).UnixMicro(),
				SiteRouteID: 10, Host: "demo.example", RemoteAddr: "192.0.2.1", NodeID: "PRIVATE", Scenario: "openflare/repeated-429", ScenarioVersion: "1.0", EventCount: 11,
				RequestIDs: id + "," + fmt.Sprintf("%032x", i),
			})
		}
		require.NoError(t, st.AccessLogs.BatchInsertTemporal(ctx, rows))
		var user *identity.User
		router := testhelper.NewTestGinEngine(func(c *gin.Context) {
			if user != nil {
				oauth.SetToContext(c, oauth.UserObjKey, user)
			}
		})
		router.GET("/timeline", TemporalEvidenceHandler)
		read := func(query string, status int) temporalPage {
			t.Helper()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/timeline?"+query, nil))
			require.Equal(t, status, rec.Code, rec.Body.String())
			require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			require.NotContains(t, rec.Body.String(), "PRIVATE")
			require.NotContains(t, rec.Body.String(), "blocked")
			var out response.Response[temporalPage]
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			return out.Data
		}
		const ip = "remote_addr=::ffff:192.0.2.1"
		const scoped = ip + "&site_route_id=10&exact_host=DEMO.example."
		read(ip, http.StatusNotFound)
		user = &admin
		for _, bad := range []string{ip + "/32", ip + "&site_route_id=10", ip + "&request_id=" + id, scoped + "&request_id=", ip + "&until=invalid", ip + "&before_id=bad", ip + "&since=2001-01-01T00:00:00Z"} {
			read(bad, http.StatusBadRequest)
		}
		require.Empty(t, read(scoped+"&until="+url.QueryEscape(now.Add(time.Second).Format(time.RFC3339Nano)), http.StatusOK).Items)
		require.Empty(t, read(ip+"&site_route_id=11&exact_host=demo.example", http.StatusOK).Items)
		require.Empty(t, read(scoped+"&request_id="+strings.Repeat("b", 32), http.StatusOK).Items)
		page := read(scoped+"&request_id="+id, http.StatusOK)
		require.True(t, page.HasMore)
		require.Len(t, page.Items, 8)
		require.Equal(t, []string{id, fmt.Sprintf("%032x", 9)}, page.Items[0].RequestIDs)
		last := page.Items[7]
		next := read(scoped+"&request_id="+id+"&until="+page.Until.Format(time.RFC3339Nano)+"&before="+last.End.Format(time.RFC3339Nano)+"&before_id="+last.EvidenceID, http.StatusOK)
		require.False(t, next.HasMore)
		require.Len(t, next.Items, 1)
		require.Equal(t, rows[0].EvidenceID, next.Items[0].EvidenceID)

		unmatched := ip + "&site_route_id=0&exact_host=demo.example&request_id=" + id
		require.Empty(t, read(unmatched, http.StatusOK).Items)
		scan := rows[0]
		scan.SiteRouteID, scan.Scenario, scan.EvidenceID = 0, "openflare/unrouted-probing", strings.Repeat("c", 64)
		require.NoError(t, st.AccessLogs.BatchInsertTemporal(ctx, []m.TemporalEvidence{scan}))
		items := read(unmatched, http.StatusOK).Items
		require.Len(t, items, 1)
		require.Equal(t, scan.EvidenceID, items[0].EvidenceID)
	})
}
