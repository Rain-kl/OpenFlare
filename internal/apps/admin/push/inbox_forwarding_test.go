// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push/internal/store"
	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newForwardingTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	g := r.Group("/api/v1/admin/push")
	g.GET("/inbox-forwarding", GetInboxForwarding)
	g.PUT("/inbox-forwarding", UpdateInboxForwarding)
	return r
}

func TestInboxForwardingValidationAndHidesCredentials(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	mr := miniredis.RunT(t)

	larkCh := &model.PushChannel{Name: "lark_ops", Type: "lark", URL: "https://open.feishu.cn/secret", Token: "lark-secret-token", Other: "{}", Enabled: true}
	emailCh := &model.PushChannel{Name: "email_ops", Type: "email", URL: "smtp.example.com:587", Token: "smtp-user", Other: "smtp-pass", Enabled: true}
	disabledCh := &model.PushChannel{Name: "webhook_off", Type: "custom", URL: "https://example.com/hook", Other: `{"text":"$content"}`, Enabled: false}
	require.NoError(t, conn.Create(larkCh).Error)
	require.NoError(t, conn.Create(emailCh).Error)
	require.NoError(t, conn.Create(disabledCh).Error)
	require.NoError(t, conn.Model(disabledCh).Update("enabled", false).Error)

	task.AsynqClient = asynq.NewClient(asynq.RedisClientOpt{Addr: mr.Addr()})
	defer func() {
		_ = task.AsynqClient.Close()
		task.AsynqClient = nil
	}()

	r := newForwardingTestRouter()

	// GET hides credentials.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/push/inbox-forwarding", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "lark-secret-token")
	assert.NotContains(t, w.Body.String(), "smtp-pass")
	assert.NotContains(t, w.Body.String(), "https://open.feishu.cn/secret")

	putJSON := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/push/inbox-forwarding", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}
	assert.Equal(t, http.StatusBadRequest, putJSON(`{"enabled":true,"routes":[]}`).Code)
	assert.Equal(t, http.StatusBadRequest, putJSON(fmt.Sprintf(`{"enabled":true,"routes":[{"channel_id":%d,"min_priority":"P1","targets":[]}]}`, disabledCh.ID)).Code)
	assert.Equal(t, http.StatusBadRequest, putJSON(fmt.Sprintf(`{"enabled":true,"routes":[{"channel_id":%d,"min_priority":"P0","targets":[]}]}`, emailCh.ID)).Code)
	assert.Equal(t, http.StatusBadRequest, putJSON(fmt.Sprintf(`{"enabled":true,"routes":[{"channel_id":%d,"min_priority":"P0","targets":["not-an-email"]}]}`, emailCh.ID)).Code)
	// Reject RFC 5322 display-name format which smtp.Rcpt cannot accept.
	assert.Equal(t, http.StatusBadRequest, putJSON(fmt.Sprintf(`{"enabled":true,"routes":[{"channel_id":%d,"min_priority":"P0","targets":["Ops <ops@example.com>"]}]}`, emailCh.ID)).Code)

	// Allow saving valid enabled policy.
	valid := fmt.Sprintf(`{"enabled":true,"routes":[{"channel_id":%d,"min_priority":"P1","targets":[]},{"channel_id":%d,"min_priority":"P0","targets":["ops@example.com"]}]}`, larkCh.ID, emailCh.ID)
	rec := putJSON(valid)
	require.Equal(t, http.StatusOK, rec.Code)

	// Delete email channel and confirm GET flags ChannelMissing without leaking secrets.
	require.NoError(t, store.DeletePushChannel(context.Background(), emailCh))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/push/inbox-forwarding", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Data InboxForwardingPolicyView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	var foundMissing bool
	for _, route := range resp.Data.Routes {
		if route.ChannelID == emailCh.ID {
			foundMissing = route.ChannelMissing && !route.ChannelEnabled && route.ChannelName == "email_ops" && route.ChannelType == "email"
		}
	}
	assert.True(t, foundMissing)

	// Saving disabled policy must preserve deleted channel's name and type.
	disabledSave := fmt.Sprintf(`{"enabled":false,"routes":[{"channel_id":%d,"min_priority":"P0","targets":["ops@example.com"]}]}`, emailCh.ID)
	rec = putJSON(disabledSave)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Routes, 1)
	assert.Equal(t, "email_ops", resp.Data.Routes[0].ChannelName)
	assert.Equal(t, "email", resp.Data.Routes[0].ChannelType)
	assert.True(t, resp.Data.Routes[0].TargetRequired)
}

func TestInboxForwardingPriorityMatrixAndReplay(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	mr := miniredis.RunT(t)

	require.NoError(t, conn.Create(&fixtures.User{ID: 10, Username: "admin_fwd", Nickname: "Admin", Password: "*", IsActive: true, IsAdmin: true}).Error)

	larkCh := &model.PushChannel{Name: "lark_duty", Type: "lark", URL: "https://open.feishu.cn/hook", Other: "", Enabled: true}
	emailCh := &model.PushChannel{Name: "email_ops", Type: "email", URL: "smtp.example.com:587", Token: "user", Other: "pass", Enabled: true}
	require.NoError(t, conn.Create(larkCh).Error)
	require.NoError(t, conn.Create(emailCh).Error)

	task.AsynqClient = asynq.NewClient(asynq.RedisClientOpt{Addr: mr.Addr()})
	task.RegisterHandler(SendNotificationTask, &PushHandler{})
	task.RegisterTaskMeta(SendNotificationMeta)
	defer func() {
		_ = task.AsynqClient.Close()
		task.AsynqClient = nil
	}()

	var listenerActive atomic.Bool
	listenerActive.Store(true)
	listener.OnInboxMessageCreated(func(ctx context.Context, event listener.InboxMessageCreated) {
		if listenerActive.Load() {
			HandleInboxMessageCreated(ctx, event)
		}
	})
	defer listenerActive.Store(false)

	ctx := context.Background()
	_, err := updateInboxForwarding(ctx, UpdateInboxForwardingRequest{
		Enabled: true,
		Routes: []UpdateInboxForwardingRouteRequest{
			{ChannelID: larkCh.ID, MinPriority: "P1"},
			{ChannelID: emailCh.ID, MinPriority: "P0", Targets: []string{"ops@example.com"}},
		},
	})
	require.NoError(t, err)

	countTasks := func() int64 {
		var n int64
		require.NoError(t, conn.Model(&model.TaskExecution{}).Where("task_type = ?", SendNotificationTask).Count(&n).Error)
		return n
	}

	expectedDeltas := []struct {
		prio  cpinbox.Priority
		delta int64
	}{
		{cpinbox.P0, 2},
		{cpinbox.P1, 1},
		{cpinbox.P2, 0},
		{cpinbox.P3, 0},
	}

	for i, tc := range expectedDeltas {
		before := countTasks()
		_, pErr := cpinbox.Publish(ctx, cpinbox.Message{
			EventID:  fmt.Sprintf("evt-%d", i),
			Source:   "node_observability",
			Priority: tc.prio,
			Title:    fmt.Sprintf("Alert %s", tc.prio),
			Content:  "Details",
			Link:     "/nodes/detail?id=42",
			LinkText: "View",
		})
		require.NoError(t, pErr)
		DefaultTrigger.Wait()
		assert.Equal(t, tc.delta, countTasks()-before, "priority %s", tc.prio)
	}

	// Replay same event produces 0 additional tasks.
	before := countTasks()
	res, err := cpinbox.Publish(ctx, cpinbox.Message{
		EventID:  "evt-0",
		Source:   "node_observability",
		Priority: cpinbox.P0,
		Title:    "Alert P0 replay",
		Content:  "Details",
	})
	require.NoError(t, err)
	assert.False(t, res.Created)
	DefaultTrigger.Wait()
	assert.Equal(t, before, countTasks())

	// Disabling forwarding stops dispatch while still persisting the inbox message.
	_, err = updateInboxForwarding(ctx, UpdateInboxForwardingRequest{Enabled: false, Routes: []UpdateInboxForwardingRouteRequest{}})
	require.NoError(t, err)
	afterDisable, err := cpinbox.Publish(ctx, cpinbox.Message{
		EventID:  "evt-after-off",
		Source:   "service_availability",
		Priority: cpinbox.P0,
		Title:    "Outage",
		Content:  "Still stored",
	})
	require.NoError(t, err)
	assert.True(t, afterDisable.Created)
	DefaultTrigger.Wait()
	assert.Equal(t, before, countTasks())
}
