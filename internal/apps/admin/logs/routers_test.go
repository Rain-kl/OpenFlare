// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setupLogsTestRouter(t *testing.T, enableLogstore bool) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	origDBCfg := config.Config.Database
	config.Config.Database.Enabled = false
	logstore.ResetForTest()

	gormDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := gormDB.AutoMigrate(&model.SystemConfig{}, &fixtures.User{}, &analyticsmodel.UserAccessLog{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	db.SetDB(gormDB)

	if enableLogstore {
		logstore.SetConfigReader(func(_ context.Context, key string) (string, error) {
			if key == "log_database" {
				return "sqlite", nil
			}
			return "", nil
		})
	} else {
		logstore.SetConfigReader(func(_ context.Context, _ string) (string, error) {
			return "", errors.New("logstore unavailable")
		})
	}

	t.Cleanup(func() {
		logstore.ResetForTest()
		config.Config.Database = origDBCfg
		db.SetDB(nil)
	})

	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	group := r.Group("/api/v1/admin/logs")
	group.GET("", GetLogs)
	group.GET("/access", GetAccessLogs)
	group.GET("/analytics", GetLogsAnalytics)
	return r, gormDB
}

func TestGetLogsPaginationAndNegativeCursorValidation(t *testing.T) {
	origBuf := logger.GlobalRingBuffer
	buf := logger.NewLogRingBuffer(16)
	_, _ = buf.Write([]byte("line-1\nline-2\nline-3\n"))
	logger.GlobalRingBuffer = buf
	t.Cleanup(func() { logger.GlobalRingBuffer = origBuf })

	r, _ := setupLogsTestRouter(t, false)

	// Valid query returns latest entries and next cursor.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs?cursor=0&limit=2", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /logs = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Data logsResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode logs response: %v", err)
	}
	if len(resp.Data.Lines) != 2 || !resp.Data.HasMore || resp.Data.NextCursor != 1 {
		t.Fatalf("unexpected logs pagination payload: %+v", resp.Data)
	}

	// Negative cursor must fail with 400.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs?cursor=-1", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("negative cursor status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestGetAccessLogsAndAnalytics(t *testing.T) {
	// Disabled logstore returns 400 on access logs and analytics.
	disabledRouter, _ := setupLogsTestRouter(t, false)
	for _, endpoint := range []string{"/api/v1/admin/logs/access", "/api/v1/admin/logs/analytics"} {
		w := httptest.NewRecorder()
		disabledRouter.ServeHTTP(w, httptest.NewRequest(http.MethodGet, endpoint, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s when disabled = %d, want 400", endpoint, w.Code)
		}
	}

	r, gormDB := setupLogsTestRouter(t, true)
	now := time.Now().UTC()
	users := []fixtures.User{
		{ID: 101, Username: "alice", Nickname: "Alice Admin", Email: "alice@example.com"},
		{ID: 102, Username: "bob", Nickname: "Bob Ops", Email: "bob@example.com"},
	}
	for i := range users {
		if err := gormDB.Create(&users[i]).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}
	accessLogs := []analyticsmodel.UserAccessLog{
		{
			ID:        1,
			UserID:    101,
			Path:      "/api/v1/admin/status",
			Method:    "GET",
			IP:        "192.0.2.10",
			UserAgent: "Mozilla/5.0 Chrome/126.0.0.0 Safari/537.36",
			Status:    http.StatusOK,
			Latency:   12,
			CreatedAt: now,
		},
		{
			ID:        2,
			UserID:    101,
			Path:      "/api/v1/admin/users",
			Method:    "GET",
			IP:        "192.0.2.10",
			UserAgent: "Mozilla/5.0 Chrome/126.0.0.0 Safari/537.36",
			Status:    http.StatusOK,
			Latency:   18,
			CreatedAt: now,
		},
		{
			ID:        3,
			UserID:    102,
			Path:      "/api/v1/sites",
			Method:    "GET",
			IP:        "192.0.2.11",
			UserAgent: "Mozilla/5.0 Firefox/128.0",
			Status:    http.StatusOK,
			Latency:   8,
			CreatedAt: now,
		},
	}
	for i := range accessLogs {
		if err := gormDB.Create(&accessLogs[i]).Error; err != nil {
			t.Fatalf("seed access log: %v", err)
		}
	}

	// Query filtered by username enriches matching records with user profile.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/access?username=alice", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /logs/access = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var accessResp struct {
		Data accessLogsResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accessResp); err != nil {
		t.Fatalf("decode access logs: %v", err)
	}
	if accessResp.Data.Total != 2 || len(accessResp.Data.List) != 2 {
		t.Fatalf("unexpected access logs count: total=%d len=%d", accessResp.Data.Total, len(accessResp.Data.List))
	}
	if accessResp.Data.List[0].Username != "alice" || accessResp.Data.List[0].Nickname != "Alice Admin" {
		t.Fatalf("expected enriched user profile, got %+v", accessResp.Data.List[0])
	}

	// Unmatched username returns empty list cleanly without scanning log rows.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/access?username=nobody", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("unmatched username status = %d, want 200", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accessResp); err != nil {
		t.Fatalf("decode empty access logs: %v", err)
	}
	if accessResp.Data.Total != 0 || len(accessResp.Data.List) != 0 {
		t.Fatalf("expected empty result for unknown username, got %+v", accessResp.Data)
	}

	// Malformed time filter returns 400 instead of silently ignoring.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/access?start_time=not-a-timestamp", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("malformed start_time status = %d, want 400", w.Code)
	}

	// Analytics enriches top active users using shared profile loader.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/analytics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /logs/analytics = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var analyticsResp struct {
		Data logsAnalyticsResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &analyticsResp); err != nil {
		t.Fatalf("decode analytics: %v", err)
	}
	if len(analyticsResp.Data.TopUsers) != 2 || analyticsResp.Data.TopUsers[0].Username != "alice" || analyticsResp.Data.TopUsers[0].Count != 2 {
		t.Fatalf("unexpected analytics top_users: %+v", analyticsResp.Data.TopUsers)
	}
	if len(analyticsResp.Data.Browsers) == 0 || len(analyticsResp.Data.Trend) == 0 {
		t.Fatalf("expected non-empty trend and browser distributions: %+v", analyticsResp.Data)
	}
}
