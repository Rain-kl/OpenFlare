// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package ping

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/nodeops"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPingRouterTestEnv(t *testing.T) func() {
	t.Helper()
	conn, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	require.NoError(t, conn.AutoMigrate(&fixtures.OpenFlareNode{}, &fixtures.OpenFlarePingTask{}, &model.OpenFlarePingRecord{}))
	db.SetDB(conn)
	logstore.ResetForTest()
	logstore.SetConfigReader(func(context.Context, string) (string, error) { return "", nil })
	return func() {
		StopScheduler()
		logstore.ResetForTest()
		db.SetDB(nil)
	}
}

func newPingTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	r.GET("/ping-tasks", ListTasksHandler)
	r.POST("/ping-tasks", CreateTaskHandler)
	r.POST("/ping-tasks/:id/update", UpdateTaskHandler)
	r.POST("/ping-tasks/batch-update", BatchUpdateTasksHandler)
	r.POST("/ping-tasks/:id/delete", DeleteTaskHandler)
	r.POST("/ping-tasks/delete", BatchDeleteTasksHandler)
	r.POST("/ping-tasks/order", ReorderTasksHandler)
	r.GET("/nodes/:id/ping-records", GetNodePingRecordsHandler)
	return r
}

func doPingRequest(router *gin.Engine, method, path string, payload any) *httptest.ResponseRecorder {
	var body bytes.Buffer
	if payload != nil {
		_ = json.NewEncoder(&body).Encode(payload)
	}
	req := httptest.NewRequest(method, path, &body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestPingHandlersErrorMappingAndDBSanitization(t *testing.T) {
	cleanup := setupPingRouterTestEnv(t)
	defer cleanup()
	ctx := context.Background()
	router := newPingTestRouter()

	node := &fixtures.OpenFlareNode{
		NodeID: "edge-ping-r1", Name: "R1", AccessToken: "tok", NodeType: "edge_node", IP: "203.0.113.10", Status: "online", CapabilitiesJSON: "[]",
	}
	require.NoError(t, db.DB(ctx).Create(node).Error)

	badCreate := doPingRequest(router, http.MethodPost, "/ping-tasks", TaskInput{Name: "   ", Type: "icmp", Target: "1.1.1.1", Interval: 60})
	assert.Equal(t, http.StatusBadRequest, badCreate.Code, badCreate.Body.String())

	created := doPingRequest(router, http.MethodPost, "/ping-tasks", TaskInput{
		Name: "Edge Probe", Type: "tcp", Target: "1.1.1.1:443", Interval: 60, Clients: []string{node.NodeID, node.NodeID},
	})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())

	var createEnv struct {
		Data nodeops.OpenFlarePingTask `json:"data"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createEnv))
	taskID := createEnv.Data.ID
	require.NotZero(t, taskID)

	missingUpdate := doPingRequest(router, http.MethodPost, "/ping-tasks/99999/update", TaskInput{
		Name: "Updated", Type: "icmp", Target: "1.1.1.1", Interval: 60,
	})
	assert.Equal(t, http.StatusNotFound, missingUpdate.Code, missingUpdate.Body.String())

	badBatch := doPingRequest(router, http.MethodPost, "/ping-tasks/batch-update", BatchUpdateTasksInput{
		Tasks: []TaskUpdateInput{{ID: 0, Name: "X", Type: "icmp", Target: "1.1.1.1", Interval: 60}},
	})
	assert.Equal(t, http.StatusBadRequest, badBatch.Code, badBatch.Body.String())

	missingReorder := doPingRequest(router, http.MethodPost, "/ping-tasks/order", map[string]int{"99999": 10})
	assert.Equal(t, http.StatusNotFound, missingReorder.Code, missingReorder.Body.String())

	missingNodeRecords := doPingRequest(router, http.MethodGet, "/nodes/99999/ping-records", nil)
	assert.Equal(t, http.StatusNotFound, missingNodeRecords.Code, missingNodeRecords.Body.String())

	okRecords := doPingRequest(router, http.MethodGet, fmt.Sprintf("/nodes/%d/ping-records?hours=1&max_points=50", node.ID), nil)
	assert.Equal(t, http.StatusOK, okRecords.Code, okRecords.Body.String())

	// Closed/unavailable DB must return sanitized 500 rather than leaking raw error via 400.
	db.SetDB(nil)
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{method: http.MethodGet, path: "/ping-tasks"},
		{method: http.MethodPost, path: "/ping-tasks", body: TaskInput{Name: "P", Type: "icmp", Target: "1.1.1.1", Interval: 60}},
		{method: http.MethodPost, path: fmt.Sprintf("/ping-tasks/%d/update", taskID), body: TaskInput{Name: "P", Type: "icmp", Target: "1.1.1.1", Interval: 60}},
		{method: http.MethodPost, path: fmt.Sprintf("/ping-tasks/%d/delete", taskID)},
		{method: http.MethodGet, path: fmt.Sprintf("/nodes/%d/ping-records", node.ID)},
	} {
		rec := doPingRequest(router, tc.method, tc.path, tc.body)
		assert.Equal(t, http.StatusInternalServerError, rec.Code, tc.path)
		assert.Contains(t, rec.Body.String(), errPingOperationFailed)
		assert.NotContains(t, rec.Body.String(), "database")
	}
}

func TestDownsamplePingRecordsRespectsMaxPointsAndSchedulerConcurrency(t *testing.T) {
	now := time.Now().UTC()
	since := now.Add(-100 * time.Minute)
	var records []*model.OpenFlarePingRecord
	for i := range 250 {
		val := 20 + i%15
		if i%2 == 1 {
			val = -1
		}
		records = append(records, &model.OpenFlarePingRecord{
			TaskID: 1, RecordedAt: since.Add(time.Duration(i*24) * time.Second), Value: val,
		})
	}
	sampled := downsamplePingRecords(records, since, now, 50)
	require.LessOrEqual(t, len(sampled), 50)
	require.NotEmpty(t, sampled)

	cleanup := setupPingRouterTestEnv(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).Create(&fixtures.OpenFlarePingTask{
		Name: "sched-1", Clients: nodeops.StringSliceJSON{"edge-1"}, Type: "icmp", Target: "1.1.1.1", Interval: 30,
	}).Error)

	StartScheduler(ctx)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ReloadSchedule(ctx)
		}()
	}
	wg.Wait()
	StartScheduler(ctx) // Idempotent re-entry must not stack shutdown hooks.
	StopScheduler()
}
