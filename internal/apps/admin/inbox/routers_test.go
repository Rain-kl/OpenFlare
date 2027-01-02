// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestRouter(user *identity.User) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	r.Use(func(c *gin.Context) {
		c.Set(oauth.UserObjKey, user)
		c.Next()
	})
	g := r.Group("/api/v1/admin/inbox")
	g.GET("/summary", GetSummary)
	g.GET("/messages", ListMessages)
	g.GET("/messages/:id", GetMessage)
	g.PUT("/messages/:id/read-state", SetReadState)
	g.POST("/read-all", MarkReadAll)
	return r
}

func TestAdminInboxHandlers(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := context.Background()

	require.NoError(t, conn.Where("username <> ?", "system").Delete(&fixtures.User{}).Error)
	adminA := &fixtures.User{ID: 201, Username: "admin_a", Nickname: "A", Password: "*", IsActive: true, IsAdmin: true}
	adminB := &fixtures.User{ID: 202, Username: "admin_b", Nickname: "B", Password: "*", IsActive: true, IsAdmin: true}
	require.NoError(t, conn.Create(adminA).Error)
	require.NoError(t, conn.Create(adminB).Error)

	p0, err := cpinbox.Publish(ctx, cpinbox.Message{
		EventID: "e1", Source: "service_availability", Priority: cpinbox.P0, Title: "Outage", Content: "All down",
	})
	require.NoError(t, err)
	_, err = cpinbox.Publish(ctx, cpinbox.Message{
		EventID: "e2", Source: "node_connection", Priority: cpinbox.P1, Title: "Offline", Content: "NRT-01 down",
	})
	require.NoError(t, err)

	lateAdmin := &fixtures.User{ID: 203, Username: "admin_c", Nickname: "C", Password: "*", IsActive: true, IsAdmin: true}
	require.NoError(t, conn.Create(lateAdmin).Error)

	routerA := newTestRouter(&identity.User{ID: adminA.ID, Username: adminA.Username, IsAdmin: true, IsActive: true})
	routerB := newTestRouter(&identity.User{ID: adminB.ID, Username: adminB.Username, IsAdmin: true, IsActive: true})
	routerC := newTestRouter(&identity.User{ID: lateAdmin.ID, Username: lateAdmin.Username, IsAdmin: true, IsActive: true})

	// Summary for adminA returns 2 unread.
	w := httptest.NewRecorder()
	routerA.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/inbox/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var sumResp struct {
		Data cpinbox.Summary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sumResp))
	assert.Equal(t, int64(2), sumResp.Data.UnreadCount)

	// Late admin gets 404 for message created before joining.
	w = httptest.NewRecorder()
	routerC.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/admin/inbox/messages/%d", p0.MessageID), nil))
	assert.Equal(t, http.StatusNotFound, w.Code)

	// GET detail does not mark read.
	w = httptest.NewRecorder()
	routerA.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/admin/inbox/messages/%d", p0.MessageID), nil))
	require.Equal(t, http.StatusOK, w.Code)
	var detailResp struct {
		Data cpinbox.MessageItem `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detailResp))
	assert.False(t, detailResp.Data.Read)

	// PUT read-state marks read for adminA only.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/admin/inbox/messages/%d/read-state", p0.MessageID), bytes.NewBufferString(`{"read":true}`))
	req.Header.Set("Content-Type", "application/json")
	routerA.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detailResp))
	assert.True(t, detailResp.Data.Read)

	// adminB still sees 2 unread.
	w = httptest.NewRecorder()
	routerB.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/inbox/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sumResp))
	assert.Equal(t, int64(2), sumResp.Data.UnreadCount)

	// Filtered batch read for adminB marks only P0.
	batchBody, _ := json.Marshal(map[string]any{
		"priority":       "P0",
		"max_message_id": sumResp.Data.LatestMessageID,
	})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/inbox/read-all", bytes.NewReader(batchBody))
	req.Header.Set("Content-Type", "application/json")
	routerB.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var batchResp struct {
		Data MarkReadAllResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &batchResp))
	assert.Equal(t, int64(1), batchResp.Data.Updated)

	// Remaining unread for adminB is 1.
	w = httptest.NewRecorder()
	routerB.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/inbox/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sumResp))
	assert.Equal(t, int64(1), sumResp.Data.UnreadCount)

	// Filtered list query returns only unread P1 node_connection message.
	w = httptest.NewRecorder()
	routerB.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/inbox/messages?unread=true&priority=P1&source=node_connection&page=1&page_size=10", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var listResp struct {
		Data cpinbox.ListResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	assert.Equal(t, int64(1), listResp.Data.Total)
	require.Len(t, listResp.Data.Results, 1)
	assert.Equal(t, "node_connection", listResp.Data.Results[0].Source)

	// Invalid priority, missing read field, and invalid message ID return 400.
	w = httptest.NewRecorder()
	routerA.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/inbox/messages?priority=P9", nil))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/admin/inbox/messages/%d/read-state", p0.MessageID), bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	routerA.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	routerA.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/inbox/messages/not-a-number", nil))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Late admin cannot mutate read state of an older message (404).
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/admin/inbox/messages/%d/read-state", p0.MessageID), bytes.NewBufferString(`{"read":true}`))
	req.Header.Set("Content-Type", "application/json")
	routerC.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Unauthenticated request returns 401.
	routerAnon := newTestRouter(nil)
	w = httptest.NewRecorder()
	routerAnon.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/inbox/summary", nil))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
