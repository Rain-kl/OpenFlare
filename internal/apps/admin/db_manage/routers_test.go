// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db_manage

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setupDBManageRouter(t *testing.T, withDB bool) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	origDB := config.Config.Database
	t.Cleanup(func() {
		config.Config.Database = origDB
		db.SetDB(nil)
	})

	config.Config.Database.Enabled = false
	var gormDB *gorm.DB
	if withDB {
		dbPath := filepath.Join(t.TempDir(), "manage.db")
		config.Config.Database.SQLitePath = dbPath
		var err error
		gormDB, err = gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
		if err != nil {
			t.Fatalf("open sqlite db: %v", err)
		}
		if err := gormDB.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, note TEXT)`).Error; err != nil {
			t.Fatalf("create items table: %v", err)
		}
		longText := strings.Repeat("x", maxStringLength+25)
		if err := gormDB.Exec(`INSERT INTO items (name, note) VALUES (?, ?), (?, ?)`, "alpha", longText, "beta", "short").Error; err != nil {
			t.Fatalf("seed items table: %v", err)
		}
		db.SetDB(gormDB)
	} else {
		db.SetDB(nil)
	}

	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	group := r.Group("/api/v1/admin/db-manage")
	group.GET("/overview", GetDBOverview)
	group.GET("/tables", ListDBTables)
	group.GET("/table-data", GetDBTableData)
	group.POST("/query", ExecuteSQL)
	return r, gormDB
}

func TestDBOverviewAndTables(t *testing.T) {
	r, _ := setupDBManageRouter(t, true)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/db-manage/overview", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("overview status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var overviewResp struct {
		Data DBOverviewResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &overviewResp); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if overviewResp.Data.Type != "sqlite" || overviewResp.Data.TableCount != 1 || overviewResp.Data.Size == "0 B" {
		t.Fatalf("unexpected overview payload: %+v", overviewResp.Data)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/db-manage/tables", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tables status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var tablesResp struct {
		Data []string `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tablesResp); err != nil {
		t.Fatalf("decode tables: %v", err)
	}
	if len(tablesResp.Data) != 1 || tablesResp.Data[0] != "items" {
		t.Fatalf("tables = %v, want [items]", tablesResp.Data)
	}
}

func TestDBTableDataPaginationTruncationAndErrors(t *testing.T) {
	r, _ := setupDBManageRouter(t, true)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/db-manage/table-data?table=items&page=1&pageSize=1", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("table-data status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var tableResp struct {
		Data TableDataResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tableResp); err != nil {
		t.Fatalf("decode table-data: %v", err)
	}
	if tableResp.Data.Total != 2 || len(tableResp.Data.Results) != 1 {
		t.Fatalf("unexpected pagination result: total=%d rows=%d", tableResp.Data.Total, len(tableResp.Data.Results))
	}
	note, _ := tableResp.Data.Results[0]["note"].(string)
	if !strings.HasSuffix(note, "...") || len([]rune(note)) != maxStringLength+3 {
		t.Fatalf("expected truncated note of %d runes with ellipsis, got %d runes (%q)", maxStringLength+3, len([]rune(note)), note)
	}

	// Missing table returns 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/db-manage/table-data?table=missing_table", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing table status = %d, want 400", w.Code)
	}

	// Uninitialized DB returns 500.
	uninitRouter, _ := setupDBManageRouter(t, false)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/db-manage/overview", nil)
	uninitRouter.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("uninitialized overview status = %d, want 500", w.Code)
	}
}

func TestExecuteSQLSelectMutationAndValidation(t *testing.T) {
	r, _ := setupDBManageRouter(t, true)

	doQuery := func(sqlText string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(ExecuteSQLRequest{SQL: sqlText})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/db-manage/query", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}

	// Select returns full untruncated string.
	w := doQuery("SELECT id, name, note FROM items ORDER BY id")
	if w.Code != http.StatusOK {
		t.Fatalf("select query status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var selectResp struct {
		Data ExecuteSQLResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &selectResp); err != nil {
		t.Fatalf("decode select response: %v", err)
	}
	if selectResp.Data.Type != "select" || selectResp.Data.AffectedRows != 2 {
		t.Fatalf("unexpected select response: %+v", selectResp.Data)
	}
	if note, _ := selectResp.Data.Results[0]["note"].(string); len(note) != maxStringLength+25 {
		t.Fatalf("expected full SQL result string length %d, got %d", maxStringLength+25, len(note))
	}

	// Mutation returns affected row count.
	w = doQuery("UPDATE items SET name = 'updated' WHERE name = 'beta'")
	if w.Code != http.StatusOK {
		t.Fatalf("mutation status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var execResp struct {
		Data ExecuteSQLResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &execResp); err != nil {
		t.Fatalf("decode exec response: %v", err)
	}
	if execResp.Data.Type != "exec" || execResp.Data.AffectedRows != 1 {
		t.Fatalf("unexpected exec response: %+v", execResp.Data)
	}

	// Whitespace-only SQL rejected with 400.
	if w := doQuery("   \t\n "); w.Code != http.StatusBadRequest {
		t.Fatalf("whitespace SQL status = %d, want 400", w.Code)
	}

	// Syntax error returns 400.
	if w := doQuery("SELECT * FROM does_not_exist"); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid SQL status = %d, want 400", w.Code)
	}
}
