// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	obs "github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	caseBatch      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	caseRequest    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	caseEvent      = "cccccccccccccccccccccccccccccccc"
	caseOtherEvent = "dddddddddddddddddddddddddddddddd"
)

func TestInvestigationHandoff(t *testing.T) {
	testdb.ForEachMigratedDB(t, exerciseInvestigationHandoff)
}

// Start at the authenticated NodePayload boundary. Do not require a network
// listener, live customer traffic, a geolocation service or a scoring model.
func investigationFixture(t *testing.T, dialect string, conn *gorm.DB) (*cpnode.OpenFlareNode, protocol.NodePayload) {
	t.Helper()
	ctx := t.Context()
	for k, v := range map[string]string{
		model.ConfigKeyLogDatabase: dialect, model.ConfigKeyLogDBMigration: "", model.ConfigKeyGeoIPProvider: "disabled", model.ConfigKeyRequestDetailCaptureEnabled: "true",
	} {
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, k, v))
	}
	const snapshot = `{"routes":[{"id":2,"domains":["example.test"],"enabled":true}]}`
	encoded, err := edgeconfig.Encode(snapshot, "[]")
	require.NoError(t, err)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(encoded)))
	release := fixtures.ConfigVersion{Version: "case-" + dialect, Engine: "pingora", IsActive: true, ReleaseSequence: 9, PayloadChecksum: digest, Checksum: digest, SnapshotJSON: snapshot, SupportFilesJSON: "[]", CreatedBy: "test"}
	require.NoError(t, conn.Create(&release).Error)
	edge := &cpnode.OpenFlareNode{NodeID: "case-edge", GeoManualOverride: true, Name: "node", NodeType: "edge_node", Engine: "pingora", AccessToken: "test-only"}
	require.NoError(t, cpnode.CreateNode(ctx, edge))
	now := time.Now().UTC().Truncate(time.Second)
	active, err := logstore.Active(ctx)
	require.NoError(t, err)
	require.NoError(t, active.AccessLogs.EnsurePartitions(ctx, now.Add(-time.Minute), now))
	const body = `{
      "access_log_batches":[{"batch_id":"%s","issued_at":%d,"logs":[{
        "request_id":"%s","logged_at_unix":%d,"started_at_unix_us":%d,"peer_addr":"192.0.2.18","remote_addr":"192.0.2.18","host":"example.test","path":"/page?PRIVATE","http_method":"GET","status_code":200,"detail_state":"collected",
        "waf":{"action":"observed"},"site_match":{"route_id":2,"release_sequence":9,"payload_checksum":"%s"},
        "detections":{"events":[{"event_id":"%s","flow_id":1,"reason":"rule"},{"event_id":"%s","flow_id":2,"reason":"rule"}]}
      }]}],
      "access_log_details":[{"batch_id":"%s","request_id":"%s","query":"q=UNREDACTED","headers":[{"name":"cookie","value":"sid=UNREDACTED_COOKIE"}],"body_state":"projected","body":"{\"password\":\"UNREDACTED_BODY\"}"}]
    }`
	data := protocol.NodePayload{
		SchemaVersion: protocol.EdgeSchemaVersion, AccessLogBatches: []protocol.AccessLogBatch{},
		Engine: "pingora", ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "192.0.2.100", Version: "0.1.0",
	}
	wire := fmt.Sprintf(body, caseBatch, now.Unix(), caseRequest, now.Add(-time.Minute).Unix(), now.Add(-time.Minute).UnixMicro(), digest, caseEvent, caseOtherEvent, caseBatch, caseRequest)
	require.NoError(t, json.Unmarshal([]byte(wire), &data))
	return edge, data
}

func investigationReader(t *testing.T, user *identity.User) func(string, int) map[string]any {
	t.Helper()
	router := testhelper.NewTestGinEngine(func(c *gin.Context) { oauth.SetToContext(c, oauth.UserObjKey, user) })
	const base = "/api/v1/d/access-logs"
	group := router.Group(base)
	group.GET("/requests", obs.SearchRequestsHandler)
	group.GET("/incidents", obs.SecurityIncidentsHandler)
	group.GET("/ip-profiles", obs.IPProfilesHandler)
	group.GET("/intelligence", obs.IntelligenceHandler(DetectorRunning, func(context.Context) bool { return false }))
	group.GET("/ip-profiles/stats", obs.IPProfileStatsHandler)
	group.GET("/:request_id/detail", obs.GetRequestDetailHandler)
	return func(url string, code int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, base+url, nil))
		require.Equal(t, code, rec.Code, rec.Body.String())
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		require.NotContains(t, rec.Body.String(), "PRIVATE")
		var result response.Response[map[string]any]
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		return result.Data
	}
}

func exerciseInvestigationHandoff(t *testing.T, dialect string, conn *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	edge, data := investigationFixture(t, dialect, conn)
	admin := identity.User{ID: idgen.NextUint64ID(), Username: "inspector", Nickname: "inspector", Email: "case@example.test", IsActive: true, IsAdmin: true}
	require.NoError(t, identity.CreateUser(ctx, &admin))
	get := investigationReader(t, &admin)

	// Make the flush deterministic without replacing the real batch writer,
	// receipt coordination, log store or optional attachment persistence.
	w := startAccessWorker(ctx, time.Hour, logstore.CommitAccessDelivery)
	closed := false
	defer func() {
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
		if !closed {
			_ = w.stop(context.Background())
		}
	}()
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{QueueAccessDelivery: w.publish, PendingAccessDelivery: w.pending, QueueAccessReadback: w.readback})
	beat := func() []string {
		t.Helper()
		result, err := agent.HeartbeatNode(ctx, edge, data)
		require.NoError(t, err)
		require.Equal(t, "security_v1", result.AccessDetailScope)
		return result.AccessLogReceipts
	}
	require.Empty(t, beat())
	data.AccessLogDetails = nil // retrying the fixed batch cannot depend on volatile attachments
	require.Empty(t, beat())
	const locate = "/requests?event_id=" + caseOtherEvent
	require.Empty(t, get(locate, http.StatusOK)["items"])
	require.NoError(t, w.stop(ctx))
	closed = true
	require.Equal(t, []string{caseBatch}, beat())
	require.Equal(t, []string{caseBatch}, beat()) // lost receipt
	request := onlyInvestigationRow(t, get(locate, http.StatusOK))
	require.Equal(t, caseRequest, request["request_id"])
	require.Equal(t, "2", request["site_route_id"])
	require.Equal(t, "/page", request["path"])
	require.Equal(t, "GET", request["http_method"])
	require.Len(t, request["detections"], 2)
	require.NotContains(t, request, "headers")
	incident := onlyInvestigationRow(t, get("/incidents", http.StatusOK))
	require.EqualValues(t, 1, incident["requests"])
	require.EqualValues(t, 2, incident["detection_count"])
	ip := onlyInvestigationRow(t, get("/ip-profiles?remote_addr=192.0.2.0/24", http.StatusOK))
	require.EqualValues(t, 1, ip["total_requests"])
	require.Equal(t, map[string]any{"status": "pending", "score": nil, "confidence": nil}, ip["assessment"])
	for _, wantMore := range []bool{true, false} {
		more, _, err := security.AnalyzeNextPage(ctx)
		require.NoError(t, err)
		require.Equal(t, wantMore, more)
	}
	scored := onlyInvestigationRow(t, get("/ip-profiles?remote_addr=192.0.2.18", http.StatusOK))["assessment"].(map[string]any)
	require.Equal(t, "scored", scored["status"])
	require.EqualValues(t, 0, scored["score"])
	require.EqualValues(t, 1, scored["confidence"])
	status := get("/intelligence", http.StatusOK)
	require.EqualValues(t, 1, status["processed"])
	require.Equal(t, true, status["capture"])
	require.Equal(t, dialect, status["database"])
	require.Len(t, status["tables"], 4)
	stats := get("/ip-profiles/stats?remote_addr=192.0.2.18", http.StatusOK)
	require.EqualValues(t, 1, stats["requests"])
	detail := get("/"+caseRequest+"/detail", http.StatusOK)
	require.Equal(t, "q=UNREDACTED", detail["query"])
	require.Equal(t, []any{map[string]any{"name": "cookie", "value": "sid=UNREDACTED_COOKIE"}}, detail["headers"])
	require.Equal(t, `{"password":"UNREDACTED_BODY"}`, detail["body"])
	var storedDetail string
	require.NoError(t, conn.Raw("SELECT detail_json FROM of_request_details WHERE request_id = ?", caseRequest).Scan(&storedDetail).Error)
	require.True(t, strings.HasPrefix(storedDetail, "enc:v1:"))
	require.NotContains(t, storedDetail, "UNREDACTED")
	active, err := logstore.Active(ctx)
	require.NoError(t, err)
	audits, total, err := active.UserAccessLogs.List(ctx, m.AccessLogFilter{UserIDs: []uint64{admin.ID}}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, audits, 1)
	require.Contains(t, audits[0].Path, caseRequest)
}

func onlyInvestigationRow(t *testing.T, data map[string]any) map[string]any {
	t.Helper()
	rows, ok := data["items"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	row, ok := rows[0].(map[string]any)
	require.True(t, ok)
	return row
}
