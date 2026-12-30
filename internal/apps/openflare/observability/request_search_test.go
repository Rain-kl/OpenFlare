// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRequestSearch(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, db *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		user := identity.User{ID: idgen.NextUint64ID(), Username: "search-test", Nickname: "search-test", Email: "search@example.test", IsActive: true, IsAdmin: true}
		require.NoError(t, identity.CreateUser(ctx, &user))
		st, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		now := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute)
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, now, now))
		requestID := strings.Repeat("a", 32)
		first, second := strings.Repeat("b", 32), strings.Repeat("c", 32)
		rule := uint32(101)
		attackGroup := fixtures.OpenFlareAttackGroup{
			ID:            12,
			Name:          "Strict SQLi",
			Levels:        map[string]string{"sql_injection": "strict"},
			RuleOverrides: map[string]string{},
		}
		require.NoError(t, db.Create(&attackGroup).Error)
		attackGroupID := int64(attackGroup.ID)
		flowOne := fixtures.OpenFlareWAFRuleGroup{
			ID:    1,
			Name:  "Edge Ingress",
			Graph: `{"schema_version":1,"nodes":[{"id":"one","type":"ip_match","label":"黑名单"}],"edges":[]}`,
		}
		flowTwo := fixtures.OpenFlareWAFRuleGroup{
			ID:    2,
			Name:  "Default Flow",
			Graph: `{"schema_version":1,"nodes":[{"id":"two","type":"security_check"}],"edges":[]}`,
		}
		require.NoError(t, db.Create(&flowOne).Error)
		require.NoError(t, db.Create(&flowTwo).Error)
		row := m.NodeAccessLog{ID: 101, LoggedAt: now, NodeID: "test", Host: "example.test", Path: "/one?PRIVATE", RemoteAddr: "192.0.2.1", RequestID: requestID, HTTPMethod: "POST", StatusCode: 200, DetailState: "collected",
			CacheStatus: "-", CacheReason: "method",
			WAFAudit:  `{"request":{"message":"PRIVATE"},"raw_units":7,"display_score":33.5,"actual_action":"observe"}`,
			WAFAction: "observed", DetectionCount: 2, SecurityEvents: []m.RequestSecurityEvent{
				{EventID: first, RuleID: &rule, FlowID: 1, FlowNodeID: "one", Reason: "rule", RuleLevel: "observe"},
				{EventID: second, RuleID: &rule, FlowID: 2, FlowNodeID: "two", AttackGroupID: &attackGroupID, Reason: "rule", RuleLevel: "observe"},
			}}
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{row, {
			ID: 102, LoggedAt: now, NodeID: "test", Host: "example.test", Path: "/legacy", RemoteAddr: "192.0.2.10",
			StatusCode: 502, ErrorReason: "origin_dns", ErrorOrigin: "c1:10881", OriginAttempts: 2,
		}}))
		router := testhelper.NewTestGinEngine(func(c *gin.Context) { oauth.SetToContext(c, oauth.UserObjKey, &user) })
		router.GET("/requests", SearchRequestsHandler)
		router.GET("/incidents", SecurityIncidentsHandler)
		router.GET("/site-posture", SitePostureHandler)
		router.GET("/ip-profiles", IPProfilesHandler)
		router.GET("/ip-profiles/stats", IPProfileStatsHandler)
		stats := func(q string, status int) profileStats {
			t.Helper()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ip-profiles/stats?"+q, nil))
			require.Equal(t, status, rec.Code, rec.Body.String())
			require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			require.NotContains(t, rec.Body.String(), "PRIVATE")
			var out response.Response[profileStats]
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			return out.Data
		}
		profiles := func(q string, status int) ipProfilePage {
			t.Helper()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ip-profiles?"+q, nil))
			require.Equal(t, status, rec.Code, rec.Body.String())
			require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			require.NotContains(t, rec.Body.String(), "PRIVATE")
			if status == http.StatusOK {
				require.NotContains(t, rec.Body.String(), `"display_score"`)
				require.NotContains(t, rec.Body.String(), "test-only")
			}
			var out response.Response[ipProfilePage]
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			return out.Data
		}
		groups := []fixtures.OpenFlareWAFIPGroup{
			{Name: "Network", Type: "subscription", SubscriptionURL: "https://example.test/PRIVATE", IPList: `["192.0.2.0/29","192.0.2.1"]`},
			{Name: "Mapped", Type: "manual", IPList: `["::ffff:192.0.2.1"]`},
			{Name: "Disabled", Type: "automatic", IPList: `["192.0.2.0/24"]`},
			{Name: "Empty legacy group", Type: "manual", IPList: "  "},
		}
		require.NoError(t, db.Create(&groups).Error)
		require.NoError(t, db.Model(&groups[2]).Update("enabled", false).Error)
		pg := profiles("", http.StatusOK)
		report := stats("remote_addr=192.0.2.1&until="+pg.Until.Format(time.RFC3339Nano), http.StatusOK)
		require.Equal(t, pg.Since, report.Since)
		require.Equal(t, pg.Until, report.Until)
		require.EqualValues(t, 1, report.Requests)
		require.EqualValues(t, 1, report.UniquePaths)
		require.EqualValues(t, 1, report.UniqueHosts)
		require.Equal(t, []profileRank{{Value: "/one", Requests: 1}}, report.TopPaths)
		require.Equal(t, []profileRank{{Value: "example.test", Requests: 1}}, report.TopHosts)
		var tally int64
		for _, sample := range report.Trend {
			tally += sample.Requests
		}
		require.EqualValues(t, 1, tally)
		require.Zero(t, stats("remote_addr=192.0.2.1&waf_action=blocked", http.StatusOK).Requests)
		stats("remote_addr=192.0.2.1/32", http.StatusBadRequest)
		stats("", http.StatusBadRequest)
		require.EqualValues(t, 2, pg.TotalIP)
		require.Len(t, pg.Items, 2)
		for _, ip := range pg.Items {
			if ip.RemoteAddr == "192.0.2.1" {
				require.Len(t, ip.Groups, 2)
				require.Equal(t, groups[0].ID, ip.Groups[0].ID)
				require.Equal(t, "Network", ip.Groups[0].Name)
				require.Equal(t, "Mapped", ip.Groups[1].Name)
			} else {
				require.Empty(t, ip.Groups)
			}
			require.Equal(t, "pending", ip.Assessment.Status)
			require.Nil(t, ip.Assessment.Score)
			require.Nil(t, ip.Assessment.Confidence)
		}
		require.EqualValues(t, 2, profiles("remote_addr=192.0.2.0/24", http.StatusOK).TotalIP)
		require.EqualValues(t, 1, profiles("remote_addr=192.0.2.0/29", http.StatusOK).TotalIP)
		profiles("remote_addr=192.0.2.0/33", http.StatusBadRequest)
		only := profiles("remote_addr=192.0.2.1&hours=720&p=0&page_size=10", http.StatusOK)
		require.EqualValues(t, 1, only.TotalIP)
		require.False(t, only.HasMore)
		next := profiles("remote_addr=192.0.2.1&hours=720&p=1&page_size=10&until="+only.Until.Format(time.RFC3339Nano), http.StatusOK)
		require.Equal(t, only.TotalIP, next.TotalIP)
		require.Equal(t, only.Since, next.Since)
		require.Empty(t, next.Items)
		require.Len(t, only.Items, 1)
		require.Equal(t, "192.0.2.1", only.Items[0].RemoteAddr)
		require.EqualValues(t, 1, only.Items[0].Success2xxCount)
		require.EqualValues(t, 1, profiles("waf_action=all", http.StatusOK).TotalIP)
		require.Empty(t, profiles("waf_action=blocked", http.StatusOK).Items)
		for _, raw := range []string{"hours=999", "p=-1", "waf_action=unknown", "until=invalid", "remote_addr=invalid"} {
			profiles(raw, http.StatusBadRequest)
		}
		require.NoError(t, db.Create(&fixtures.ProxyRoute{SiteName: "temporary-site", Enabled: true, OriginURL: "https://private-origin.example"}).Error)
		posture := func(q string, status int) sitePosturePage {
			t.Helper()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/site-posture?"+q, nil))
			require.Equal(t, status, rec.Code, rec.Body.String())
			require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			require.NotContains(t, rec.Body.String(), "private-origin")
			var out response.Response[sitePosturePage]
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			return out.Data
		}
		dashboard := posture("", http.StatusOK)
		require.Equal(t, 1, dashboard.Sites)
		require.Equal(t, 0, dashboard.ActiveSites)
		require.Equal(t, 1, dashboard.QuietSites)
		require.EqualValues(t, 1, dashboard.OutsideRoster)
		require.Len(t, dashboard.Items, 1)
		require.Equal(t, "temporary-site", dashboard.Items[0].Name)
		require.Nil(t, dashboard.Items[0].Last)
		posture("page_size=0", http.StatusBadRequest)
		incidents := func(q string, status int) incidentPage {
			t.Helper()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/incidents?"+q, nil))
			require.Equal(t, status, rec.Code, rec.Body.String())
			require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			require.NotContains(t, rec.Body.String(), "PRIVATE")
			var out response.Response[incidentPage]
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			return out.Data
		}
		for _, q := range []string{"hours=25", "hours=0", "state=unknown", "until=invalid", "until=0001-01-01T00:00:00Z", "until=2099-01-01T00:00:00Z", "page_size=999"} {
			incidents(q, http.StatusBadRequest)
		}
		list := incidents("state=ongoing", http.StatusOK)
		require.Len(t, list.Items, 1)
		hit := list.Items[0]
		require.True(t, hit.Ongoing)
		require.EqualValues(t, 2, hit.DetectionCount)
		require.EqualValues(t, 1, hit.Requests)
		require.EqualValues(t, 0, hit.Blocked)
		require.Equal(t, now, hit.First)
		require.Equal(t, now.Add(time.Microsecond), hit.Until)
		require.Empty(t, incidents("state=ended", http.StatusOK).Items)

		lookup := func(q string, status int) requestPage {
			t.Helper()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/requests?"+q, nil))
			require.Equal(t, status, rec.Code, rec.Body.String())
			require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			require.NotContains(t, rec.Body.String(), "PRIVATE")
			var out response.Response[requestPage]
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			return out.Data
		}
		drill := "exact_host=example.test&remote_addr=192.0.2.1&site_route_id=0&waf_action=all&since=" + hit.First.Format(time.RFC3339Nano) + "&until=" + hit.Until.Format(time.RFC3339Nano)
		require.Len(t, lookup(drill, http.StatusOK).Items, 1)
		require.Empty(t, lookup("exact_host=example", http.StatusOK).Items)
		require.Empty(t, lookup("site_route_id=1", http.StatusOK).Items)
		lookup("site_route_id=-1", http.StatusBadRequest)
		lookup("exact_host=example.test&host=example", http.StatusBadRequest)
		all := lookup("trend=true&page_size=1", http.StatusOK)
		require.Len(t, all.Items, 1)
		require.EqualValues(t, 60, all.BucketSeconds)
		require.GreaterOrEqual(t, len(all.Trend), 60)
		require.LessOrEqual(t, len(all.Trend), 61)
		var total, hits int64
		for _, point := range all.Trend {
			total += point.Requests
			hits += point.SecurityHits
		}
		require.EqualValues(t, 2, total)
		require.EqualValues(t, 1, hits)
		require.Empty(t, lookup("trend=true&request_id="+requestID, http.StatusOK).Trend)
		require.EqualValues(t, 2, all.TotalRecord)
		failures := lookup("status_code=502", http.StatusOK)
		require.Len(t, failures.Items, 1)
		failure := failures.Items[0].Failure
		require.NotNil(t, failure)
		require.Equal(t, "origin_dns", failure.Reason)
		require.Equal(t, "c1:10881", failure.Origin)
		require.EqualValues(t, 2, failure.Attempts)
		serverErrors := lookup("status_class=5xx", http.StatusOK)
		require.EqualValues(t, 1, serverErrors.TotalRecord)
		require.Equal(t, 502, serverErrors.Items[0].StatusCode)
		okOnly := lookup("status_class=2xx", http.StatusOK)
		require.EqualValues(t, 1, okOnly.TotalRecord)
		require.Equal(t, 200, okOnly.Items[0].StatusCode)
		require.Equal(t, "method", okOnly.Items[0].CacheReason)
		lookup("status_class=9xx", http.StatusBadRequest)
		lookup("status_class=5xx&status_code=502", http.StatusBadRequest)
		summary := lookup("http_method=POST&remote_addr=192.0.2.1&waf_action=all&rule_id=101&detail_state=collected", http.StatusOK)
		require.Len(t, summary.Items, 1)
		require.EqualValues(t, 1, summary.TotalRecord)
		require.EqualValues(t, 2, summary.Items[0].DetectionCount)
		require.Empty(t, summary.Items[0].Detections)
		require.Nil(t, summary.Items[0].Decision)
		require.Equal(t, "/one", summary.Items[0].Path)
		require.Zero(t, lookup("detail_state=available", http.StatusOK).TotalRecord)
		for _, key := range []string{"request_id=" + requestID, "event_id=" + second} {
			result := lookup(key, http.StatusOK)
			require.Len(t, result.Items, 1)
			hit := result.Items[0]
			require.Equal(t, requestID, hit.RequestID)
			require.Len(t, hit.Detections, 2)
			require.Equal(t, "Edge Ingress", hit.Detections[0].FlowName)
			require.Equal(t, "黑名单", hit.Detections[0].FlowNodeName)
			require.Equal(t, "ip_match", hit.Detections[0].FlowNodeType)
			require.Equal(t, second, hit.Detections[1].EventID)
			require.Equal(t, "Default Flow", hit.Detections[1].FlowName)
			require.Empty(t, hit.Detections[1].FlowNodeName)
			require.Equal(t, "security_check", hit.Detections[1].FlowNodeType)
			require.Equal(t, "Strict SQLi", hit.Detections[1].AttackGroupName)
			require.NotNil(t, hit.Decision)
			require.Equal(t, 33.5, *hit.Decision.DisplayScore)
		}
		for _, q := range []string{"event_id=" + first + "&node_id=other", "event_id=" + first + "&request_id=" + second, "event_id=" + requestID, "remote_addr=192.0.2.11", "rule_id=102"} {
			require.Empty(t, lookup(q, http.StatusOK).Items)
		}
		for _, q := range []string{"p=-1", "p=bad", "page_size=0", "page_size=201", "request_id=no", "event_id=" + strings.Repeat("0", 32), "http_method=FAKE", "detail_state=made_up", "waf_action=maybe", "rule_id=-5", "since=2026-01-01T00:00:00Z&until=2026-04-01T00:00:00Z"} {
			lookup(q, http.StatusBadRequest)
		}
		require.NoError(t, identity.UpdateUserActive(ctx, user.ID, false))
		lookup("", http.StatusNotFound)
		incidents("", http.StatusNotFound)
		posture("", http.StatusNotFound)
		profiles("", http.StatusNotFound)
		stats("remote_addr=192.0.2.1", http.StatusNotFound)
	})
}

func TestSitePosturePage(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	sites := []cpsite.EnabledSite{{ID: 2, SiteName: "quiet"}, {ID: 1, SiteName: "active"}, {ID: 3, SiteName: "ended"}}
	hits := []model.SiteObservations{
		{SiteRouteID: 1, LastUs: now.UnixMicro(), Ongoing: 3, Requests: 17, Blocked: 10},
		{SiteRouteID: 3, LastUs: now.Add(-model.IncidentGap).UnixMicro(), Requests: 2, Blocked: 2},
		{SiteRouteID: 0, Ongoing: 7, Requests: 13, Blocked: 8},
		{SiteRouteID: 5, Requests: 1},
	}
	first := buildSitePosture(sites, hits, now, 0, 1)
	require.True(t, first.HasMore)
	require.Len(t, first.Items, 1)
	require.Equal(t, "active", first.Items[0].Name)
	require.Equal(t, 1, first.ActiveSites)
	require.Equal(t, 2, first.QuietSites)
	require.EqualValues(t, 3, first.Ongoing)
	require.EqualValues(t, 12, first.Blocked)
	require.EqualValues(t, 14, first.OutsideRoster)
	last := buildSitePosture(sites, hits, now, 1, 2)
	require.False(t, last.HasMore)
	require.Equal(t, "quiet", last.Items[0].Name)
	require.Nil(t, last.Items[0].Last)
}
