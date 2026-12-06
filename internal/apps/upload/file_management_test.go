// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
)

func TestGetDistinctUploadTypes(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	user := fixtures.User{ID: 2222, Username: "test_user_2"}
	dbConn.Create(&user)

	customUpload := model.Upload{
		ID:        9001,
		UserID:    user.ID,
		FileName:  "custom.txt",
		FilePath:  "uploads/custom.txt",
		FileSize:  10,
		MimeType:  "text/plain",
		Extension: "txt",
		Type:      "custom_type_xyz",
		Status:    model.UploadStatusUsed,
	}
	dbConn.Create(&customUpload)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	r.GET("/api/v1/admin/uploads/types", GetDistinctUploadTypes)

	req, _ := http.NewRequest("GET", "/api/v1/admin/uploads/types", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	var resp struct {
		ErrorMsg string   `json:"error_msg"`
		Data     []string `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if resp.ErrorMsg != "" {
		t.Fatalf("unexpected error: %s", resp.ErrorMsg)
	}
	if len(resp.Data) != 1 || resp.Data[0] != "custom_type_xyz" {
		t.Errorf("expected only custom_type_xyz in types list, got: %v", resp.Data)
	}

	// Dropping underlying table must return safe 500 without leaking raw SQL table errors.
	if err := dbConn.Migrator().DropTable(&model.Upload{}); err != nil {
		t.Fatalf("drop uploads table: %v", err)
	}
	wErr := httptest.NewRecorder()
	r.ServeHTTP(wErr, req)
	if wErr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on DB error, got %d", wErr.Code)
	}
	if strings.Contains(wErr.Body.String(), "w_uploads") || strings.Contains(wErr.Body.String(), "no such table") {
		t.Fatalf("error response leaked raw SQL details: %s", wErr.Body.String())
	}
}

func TestGetFileStatsSanitizesDBError(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	if err := dbConn.Migrator().DropTable(&model.UploadStat{}); err != nil {
		t.Fatalf("drop upload_stats table: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	r.GET("/api/v1/admin/uploads/stats", GetFileStats)

	req, _ := http.NewRequest(http.MethodGet, "/api/v1/admin/uploads/stats", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on DB error, got %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "w_upload_stats") || strings.Contains(w.Body.String(), "no such table") {
		t.Fatalf("stats error leaked raw SQL details: %s", w.Body.String())
	}
}
