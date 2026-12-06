// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/diskcache"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	appshared "github.com/Rain-kl/OpenFlare/internal/shared"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestServeFileByIDAccessControl(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ResetAccessCaches()

	tempDir := t.TempDir()
	configureLocalStorageRoot(t, dbConn, tempDir)

	owner := fixtures.User{ID: 12345, Username: "file_test_user", IsActive: true}
	otherUser := fixtures.User{ID: 12346, Username: "other_user", IsActive: true}
	adminUser := fixtures.User{ID: 12347, Username: "admin_user", IsAdmin: true, IsActive: true}
	for _, u := range []*fixtures.User{&owner, &otherUser, &adminUser} {
		if err := dbConn.Create(u).Error; err != nil {
			t.Fatalf("failed to create user %d: %v", u.ID, err)
		}
	}

	tokenStr := "test-secret-token-123"
	otherToken := "other-secret-token-456"
	adminToken := "admin-secret-token-789"
	for _, tok := range []struct {
		userID uint64
		raw    string
	}{
		{owner.ID, tokenStr},
		{otherUser.ID, otherToken},
		{adminUser.ID, adminToken},
	} {
		if err := dbConn.Create(&fixtures.AccessToken{
			UserID:    tok.userID,
			Name:      "tok",
			TokenHash: identity.HashToken(tok.raw),
		}).Error; err != nil {
			t.Fatalf("failed to create token: %v", err)
		}
	}

	files := []model.Upload{
		{
			ID: 8001, UserID: owner.ID, FileName: "avatar.png", FilePath: "avatar.png",
			FileSize: 5, MimeType: "image/png", Extension: "png", Hash: "h-avatar",
			Type: "avatar", Status: model.UploadStatusUsed, AccessMode: 1,
		},
		{
			ID: 8002, UserID: owner.ID, FileName: "doc.pdf", FilePath: "doc.pdf",
			FileSize: 5, MimeType: "application/pdf", Extension: "pdf", Hash: "h-doc",
			Type: "attachment", Status: model.UploadStatusUsed, AccessMode: 1,
		},
		{
			ID: 8003, UserID: owner.ID, FileName: "secret.txt", FilePath: "secret.txt",
			FileSize: 6, MimeType: "text/plain", Extension: "txt", Hash: "h-secret",
			Type: "generic", Status: model.UploadStatusUsed, AccessMode: 0,
		},
		{
			ID: 8004, UserID: owner.ID, FileName: "missing.txt", FilePath: "missing.txt",
			FileSize: 6, MimeType: "text/plain", Extension: "txt", Hash: "h-missing",
			Type: "avatar", Status: model.UploadStatusUsed, AccessMode: 1,
		},
	}
	for name, content := range map[string]string{
		"avatar.png": "image",
		"doc.pdf":    "bytes",
		"secret.txt": "secret",
	} {
		if err := os.WriteFile(filepath.Join(tempDir, name), []byte(content), 0644); err != nil {
			t.Fatalf("failed to write %s: %v", name, err)
		}
	}
	for i := range files {
		if err := dbConn.Create(&files[i]).Error; err != nil {
			t.Fatalf("seed upload %d: %v", files[i].ID, err)
		}
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	store := cookie.NewStore([]byte("secret"))
	r.Use(sessions.Sessions("test_session", store))
	r.GET("/f/:id", ServeFileByID)
	r.PUT("/api/v1/upload/:id", oauth.LoginRequired(), UpdateMyFile)

	t.Run("whitelisted file type (avatar) accessed without authentication and supports ETag 304", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/f/8001", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d. Body: %s", w.Code, w.Body.String())
		}
		if w.Body.String() != "image" {
			t.Errorf("expected 'image', got %q", w.Body.String())
		}

		etag := w.Header().Get("ETag")
		if etag == "" {
			t.Fatal("expected ETag header")
		}
		condReq, _ := http.NewRequest("GET", "/f/8001", nil)
		condReq.Header.Set("If-None-Match", etag)
		condW := httptest.NewRecorder()
		r.ServeHTTP(condW, condReq)
		if condW.Code != http.StatusNotModified {
			t.Errorf("expected 304 Not Modified, got %d", condW.Code)
		}
	})

	t.Run("non-whitelisted file type (attachment) accessed without authentication returns 401", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/f/8002", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Errorf("expected 401, got %d. Body: %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("failed to parse JSON: %v", err)
		}
		if body["error_msg"] != appshared.UnAuthorized {
			t.Errorf("expected error_msg %q, got %v", appshared.UnAuthorized, body["error_msg"])
		}
	})

	t.Run("non-whitelisted file type (attachment) accessed with valid token succeeds", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/f/8002", nil)
		req.Header.Set("X-Access-Token", tokenStr)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK || w.Body.String() != "bytes" {
			t.Errorf("expected 200 with 'bytes', got %d (%q)", w.Code, w.Body.String())
		}
	})

	t.Run("private file access enforced for owner, non-owner, and admin", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			token  string
			status int
		}{
			{"anonymous", "", http.StatusUnauthorized},
			{"other user", otherToken, http.StatusUnauthorized},
			{"owner", tokenStr, http.StatusOK},
			{"admin", adminToken, http.StatusOK},
		} {
			req, _ := http.NewRequest("GET", "/f/8003", nil)
			if tc.token != "" {
				req.Header.Set("X-Access-Token", tc.token)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Errorf("%s: got status %d, want %d", tc.name, w.Code, tc.status)
			}
		}
	})

	t.Run("updating access_mode invalidates cached permission immediately", func(t *testing.T) {
		// Warm cache with public avatar.
		wWarm := httptest.NewRecorder()
		r.ServeHTTP(wWarm, httptest.NewRequest("GET", "/f/8001", nil))
		if wWarm.Code != http.StatusOK {
			t.Fatalf("warm fetch = %d, want 200", wWarm.Code)
		}

		// Owner switches 8001 to private (access_mode=0).
		updateReq := httptest.NewRequest(http.MethodPut, "/api/v1/upload/8001", bytes.NewBufferString(`{"access_mode":0}`))
		updateReq.Header.Set("Content-Type", "application/json")
		updateReq.Header.Set("X-Access-Token", tokenStr)
		wUpdate := httptest.NewRecorder()
		r.ServeHTTP(wUpdate, updateReq)
		if wUpdate.Code != http.StatusOK {
			t.Fatalf("update access_mode = %d, body=%s", wUpdate.Code, wUpdate.Body.String())
		}

		// Anonymous fetch must now be rejected with 401.
		wAfter := httptest.NewRecorder()
		r.ServeHTTP(wAfter, httptest.NewRequest("GET", "/f/8001", nil))
		if wAfter.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous fetch after setting private = %d, want 401", wAfter.Code)
		}
	})

	t.Run("invalid IDs return 400 and missing record or blob return 404", func(t *testing.T) {
		for _, path := range []string{"/f/abc", "/f/0"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != http.StatusBadRequest {
				t.Errorf("GET %s = %d, want 400", path, w.Code)
			}
		}
		for _, path := range []string{"/f/9999", "/f/8004"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, w.Code)
			}
		}
	})
}

func TestImageCompression(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	tempDir := t.TempDir()
	configureLocalStorageRoot(t, dbConn, tempDir)

	cache := diskcache.New(t.TempDir())
	origCacheGetter := getImageDiskCache
	getImageDiskCache = func() *diskcache.DiskCache { return cache }
	t.Cleanup(func() {
		getImageDiskCache = origCacheGetter
	})

	user := fixtures.User{ID: 555, Username: "compress_tester", IsActive: true}
	dbConn.Create(&user)

	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("failed to encode test png: %v", err)
	}

	filePath := filepath.Join(tempDir, "test_image.png")
	if err := os.WriteFile(filePath, pngBuf.Bytes(), 0644); err != nil {
		t.Fatalf("failed to write test png: %v", err)
	}

	uploadRecord := model.Upload{
		ID:         3001,
		UserID:     user.ID,
		FileName:   "test_image.png",
		FilePath:   "test_image.png",
		FileSize:   int64(pngBuf.Len()),
		MimeType:   "image/png",
		Extension:  "png",
		Type:       "avatar",
		Status:     model.UploadStatusUsed,
		AccessMode: 1,
	}
	dbConn.Create(&uploadRecord)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	r.GET("/f/:id", ServeFileByID)

	t.Run("serve original file without compress parameter", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/f/3001", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", w.Code)
		}
		if w.Header().Get("Content-Type") != "image/png" {
			t.Errorf("expected Content-Type image/png, got %s", w.Header().Get("Content-Type"))
		}
		if len(w.Body.Bytes()) != pngBuf.Len() {
			t.Errorf("expected body size %d, got %d", pngBuf.Len(), len(w.Body.Bytes()))
		}
	})

	t.Run("serve compressed WebP file with medium quality and cache hit", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/f/3001?quality=medium", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d. Body: %s", w.Code, w.Body.String())
		}
		if w.Header().Get("Content-Type") != "image/webp" {
			t.Errorf("expected Content-Type image/webp, got %s", w.Header().Get("Content-Type"))
		}

		cacheKey := imageCompressionCacheKey(&uploadRecord, imageQualityMedium)
		cachedBytes, err := cache.Get(cacheKey)
		if err != nil {
			t.Fatalf("disk cache Get(%q) returned error: %v", cacheKey, err)
		}
		if !bytes.Equal(cachedBytes, w.Body.Bytes()) {
			t.Errorf("cached compressed image differs from response")
		}

		if err := os.Remove(filePath); err != nil {
			t.Fatalf("failed to remove source image before cache-hit request: %v", err)
		}
		t.Cleanup(func() {
			if err := os.WriteFile(filePath, pngBuf.Bytes(), 0644); err != nil {
				t.Errorf("failed to restore source image: %v", err)
			}
		})

		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req)
		if w2.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", w2.Code)
		}
		if !bytes.Equal(w2.Body.Bytes(), cachedBytes) {
			t.Errorf("cache-hit response differs from cached compressed image")
		}
	})

	t.Run("serve compressed WebP file and check cache headers and 304 Not Modified", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/f/3001?quality=medium", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", w.Code)
		}

		etag := w.Header().Get("ETag")
		if etag == "" {
			t.Error("expected ETag header, got empty")
		}
		if w.Header().Get("Cache-Control") != publicCacheMaxAgeHeader {
			t.Errorf("expected Cache-Control %q, got %q", publicCacheMaxAgeHeader, w.Header().Get("Cache-Control"))
		}

		reqCond, _ := http.NewRequest("GET", "/f/3001?quality=medium", nil)
		reqCond.Header.Set("If-None-Match", etag)
		wCond := httptest.NewRecorder()
		r.ServeHTTP(wCond, reqCond)

		if wCond.Code != http.StatusNotModified {
			t.Errorf("expected status 304, got %d", wCond.Code)
		}
	})

	t.Run("serve original file with origin or invalid quality", func(t *testing.T) {
		for _, q := range []string{"origin", "maximum"} {
			req, _ := http.NewRequest("GET", "/f/3001?quality="+q, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("quality=%s status %d, want 200", q, w.Code)
			}
			if w.Header().Get("Content-Type") != "image/png" {
				t.Errorf("quality=%s Content-Type = %s, want image/png", q, w.Header().Get("Content-Type"))
			}
			if !bytes.Equal(w.Body.Bytes(), pngBuf.Bytes()) {
				t.Errorf("quality=%s response differs from original image", q)
			}
		}
	})
}

func configureLocalStorageRoot(t *testing.T, dbConn *gorm.DB, tempDir string) {
	t.Helper()
	var sc model.SystemConfig
	if err := dbConn.Where("key = ?", model.ConfigKeyStorageConfig).First(&sc).Error; err != nil {
		t.Fatalf("failed to find storage config: %v", err)
	}
	var cfg objectstore.Config
	if err := json.Unmarshal([]byte(sc.Value), &cfg); err != nil {
		t.Fatalf("failed to unmarshal storage config: %v", err)
	}
	cfg.Local.Root = tempDir
	newVal, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("failed to marshal storage config: %v", err)
	}
	sc.Value = string(newVal)
	if err := dbConn.Save(&sc).Error; err != nil {
		t.Fatalf("failed to save storage config: %v", err)
	}
	_ = db.HSetJSON(context.Background(), settings.SystemConfigRedisHashKey, sc.Key, &sc)
	settings.ResetSystemConfigRAMCacheForTest()
	objectstore.ResetCache()
}
