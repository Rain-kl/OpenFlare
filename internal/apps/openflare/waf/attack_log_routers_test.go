// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAttackLogRequestHandler(t *testing.T) {
	t.Cleanup(setupWAFTestDB(t))
	testhelper.SetupLogStoresForTest(t)
	ctx := context.Background()
	require.NoError(t, cpsecurity.CreateWAFRuleGroup(ctx, &cpsecurity.WAFRuleGroup{
		ID:    1,
		Name:  "Default",
		Graph: `{"schema_version":1,"nodes":[{"id":"inspect","type":"security_check","label":"SQL Guard"}],"edges":[]}`,
	}))
	store, err := logstore.Active(ctx)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	const id uint64 = 128401926193680388
	const preview = `{"message":"GET /?view=summary HTTP/1.1\r\n\r\n","truncated":false,"body_omitted":false}`
	const scefAudit = `{"action":"blocked","reason":"attack_protection","method":"POST","https":true,"flow_id":1,"flow_name":"Default","flow_node_id":"inspect","anomaly_score":75,"snapshot_id":"preset-crs_topology_v1","policy_id":"attack-group-12","scale_id":"anchor-70-crs430-v1","inspection_status":"complete","calibration_status":"uncalibrated_preset","raw_units":75,"raw_block_boundary":70,"decision_branch":"scoring","display_score":71.42857142857143,"max_evidence_weight":40,"group_count":2,"family_contributions":[{"family_id":"http.protocol.range","units":75}],"candidate_decision":"block","actual_action":"block","decision_reason":"score_threshold_exceeded","score_complete":true,"request":` + preview + `}`
	require.NoError(t, store.AccessLogs.BatchInsertNodeAccessLogs(ctx, []analytics.NodeAccessLog{
		{ID: id, NodeID: "edge-a", LoggedAt: now.Add(250 * time.Millisecond), WAFAction: "blocked", WAFAudit: `{"action":"blocked","anomaly_score":5,"request":` + preview + `}`},
		{ID: id + 1, NodeID: "edge-a", LoggedAt: now, WAFAction: "blocked", WAFAudit: `{"action":"blocked"}`},
		{ID: id + 2, NodeID: "edge-a", LoggedAt: now},
		{ID: id + 3, NodeID: "edge-a", LoggedAt: now.Add(500 * time.Millisecond), WAFAction: "blocked", WAFAudit: scefAudit},
	}))

	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/attack-logs", ListAttackLogsHandler)
	router.GET("/attack-logs/:id/request", GetAttackLogRequestHandler)
	get := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}
	detail := func(record uint64) *httptest.ResponseRecorder {
		return get(fmt.Sprintf("/attack-logs/%d/request?node_id=edge-a&logged_at=%d", record, now.Unix()))
	}
	list := get("/attack-logs")
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	require.Contains(t, list.Body.String(), fmt.Sprintf(`"id":"%d"`, id))
	require.Contains(t, list.Body.String(), `"anomaly_score":5`)
	require.Contains(t, list.Body.String(), fmt.Sprintf(`"id":"%d"`, id+3))
	require.Contains(t, list.Body.String(), `"raw_units":75`)
	require.Contains(t, list.Body.String(), `"raw_block_boundary":70`)
	require.Contains(t, list.Body.String(), `"display_score":71.42857142857143`)
	require.Contains(t, list.Body.String(), `"inspection_status":"complete"`)
	require.Contains(t, list.Body.String(), `"decision_branch":"scoring"`)
	require.Contains(t, list.Body.String(), `"family_contributions":[{"family_id":"http.protocol.range","units":75}]`)
	require.Contains(t, list.Body.String(), `"score_complete":true`)
	require.Contains(t, list.Body.String(), `"flow_node_name":"SQL Guard"`)
	require.Contains(t, list.Body.String(), `"flow_node_type":"security_check"`)
	require.NotContains(t, list.Body.String(), `"request"`)
	request := detail(id)
	require.Equal(t, http.StatusOK, request.Code, request.Body.String())
	require.Equal(t, "no-store", request.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"error_msg":"","data":{"request":`+preview+`}}`, request.Body.String())
	older := detail(id + 1)
	require.Equal(t, http.StatusOK, older.Code)
	require.Contains(t, older.Body.String(), `"request":null`)
	require.Equal(t, http.StatusNotFound, detail(id+2).Code)
	require.Equal(t, http.StatusBadRequest, get(fmt.Sprintf("/attack-logs/%d/request", id)).Code)
}
