// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package status

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setupStatusSQLiteTest(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	origDBCfg := config.Config.Database
	t.Cleanup(func() {
		config.Config.Database = origDBCfg
		db.SetDB(nil)
	})

	dbPath := filepath.Join(t.TempDir(), "status-test.db")
	config.Config.Database.Enabled = false
	config.Config.Database.SQLitePath = dbPath

	gormDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	if err := gormDB.Exec(`CREATE TABLE probe_marker (id INTEGER PRIMARY KEY)`).Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	db.SetDB(gormDB)

	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	admin := r.Group("/api/v1/admin")
	admin.GET("/status", GetSystemStatus)
	admin.GET("/db-info", GetDatabaseInfo)
	admin.GET("/db-export", ExportDatabase)
	return r
}

func TestSystemStatusDatabaseInfoAndSQLiteExport(t *testing.T) {
	r := setupStatusSQLiteTest(t)

	// 1. System status returns populated runtime metrics.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var sysResp struct {
		Data SystemStatusResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sysResp); err != nil {
		t.Fatalf("decode system status: %v", err)
	}
	if sysResp.Data.Uptime == "" || sysResp.Data.NumGoroutine <= 0 || sysResp.Data.Alloc == "" {
		t.Fatalf("unexpected system status payload: %+v", sysResp.Data)
	}

	// 2. Database info resolves SQLite path and live version.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/db-info", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("db-info = %d, want 200", w.Code)
	}
	var dbInfoResp struct {
		Data DatabaseInfoResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &dbInfoResp); err != nil {
		t.Fatalf("decode db-info: %v", err)
	}
	if dbInfoResp.Data.Type != "sqlite" || dbInfoResp.Data.Name != config.Config.Database.SQLitePath || dbInfoResp.Data.Version == "SQLite" {
		t.Fatalf("unexpected db-info: %+v", dbInfoResp.Data)
	}

	// 3. ExportDatabase produces a downloadable SQLite snapshot binary.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/db-export", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("db-export = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if disp := w.Header().Get("Content-Disposition"); disp != `attachment; filename="openflare.db"` {
		t.Fatalf("Content-Disposition = %q", disp)
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte("SQLite format 3\x00")) {
		t.Fatalf("exported database does not begin with SQLite header (len=%d)", w.Body.Len())
	}
}
