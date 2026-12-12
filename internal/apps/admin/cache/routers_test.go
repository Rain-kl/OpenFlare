// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cache

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/diskcache"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setupCacheTestRouter(t *testing.T, withDB bool) (*gin.Engine, *diskcache.DiskCache) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	tempCache := diskcache.New(t.TempDir())
	origProvider := getDiskCache
	getDiskCache = func() *diskcache.DiskCache { return tempCache }
	t.Cleanup(func() {
		getDiskCache = origProvider
		db.SetDB(nil)
	})

	gormDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if withDB {
		if err := gormDB.AutoMigrate(&model.SystemConfig{}); err != nil {
			t.Fatalf("migrate system_config: %v", err)
		}
	}
	db.SetDB(gormDB)

	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	group := r.Group("/api/v1/admin/cache")
	group.GET("/status", GetCacheStatus)
	group.POST("/config", UpdateCacheConfig)
	group.POST("/clear", ClearCache)
	return r, tempCache
}

func TestCacheConfigUpdateSupportsZeroTTLAndHotReload(t *testing.T) {
	r, tempCache := setupCacheTestRouter(t, true)
	ctx := context.Background()

	// Zero TTL is explicitly allowed (no expiration).
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cache/config", bytes.NewBufferString(`{"max_size_mb":256,"ttl_minutes":0,"lru_enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("update cache config with ttl=0 status = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyDiskCacheTTLMinutes)
	if err != nil || sc.Value != "0" {
		t.Fatalf("persisted ttl_minutes = %q (err=%v), want \"0\"", sc.Value, err)
	}
	status := tempCache.Status()
	if status.MaxSizeMB != 256 || status.TTLMinutes != 0 || status.LRUEnabled {
		t.Fatalf("hot-reloaded cache status mismatch: %+v", status)
	}

	// Missing ttl_minutes must be rejected as 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/cache/config", bytes.NewBufferString(`{"max_size_mb":256}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing ttl_minutes status = %d, want 400", w.Code)
	}
}

func TestCacheStatusClearAndSafeInternalError(t *testing.T) {
	r, tempCache := setupCacheTestRouter(t, true)
	if err := tempCache.Set("sample-key", []byte("hello"), diskcache.NoExpiration); err != nil {
		t.Fatalf("seed cache item: %v", err)
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/cache/status", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status endpoint = %d, want 200", w.Code)
	}
	var statusResp struct {
		Data diskcache.Status `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if statusResp.Data.KeysCount != 1 {
		t.Fatalf("expected 1 cached key before clear, got %d", statusResp.Data.KeysCount)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/cache/clear", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("clear endpoint = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if got := tempCache.Status().KeysCount; got != 0 {
		t.Fatalf("expected 0 cached keys after clear, got %d", got)
	}

	// Unmigrated DB triggers safe 500 error without leaking SQL table details.
	noDBRouter, _ := setupCacheTestRouter(t, false)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/cache/config", bytes.NewBufferString(`{"max_size_mb":64,"ttl_minutes":10,"lru_enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	noDBRouter.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("no-DB config update status = %d, want 500", w.Code)
	}
	if bytes.Contains(w.Body.Bytes(), []byte("w_system_configs")) {
		t.Fatalf("500 response leaked raw table error: %s", w.Body.String())
	}
}
