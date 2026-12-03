// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package upload

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/diskcache"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemCleanupHandler_Execute(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	deleteCount := 0
	// Mock S3 存储并记录 Delete，cleanup 不应物理删除共享对象。
	storageMock := objectstore.MockStorage(
		func(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
			return nil
		},
		func(ctx context.Context, key string) (*objectstore.Object, error) { return nil, nil },
		func(ctx context.Context, key string) error {
			deleteCount++
			return nil
		},
	)
	defer storageMock()
	objectstore.IsEnabledFunc = func() bool { return true }
	defer func() { objectstore.IsEnabledFunc = func() bool { return false } }()
	objectstore.ResetCache()

	ctx := context.Background()
	err := db.DB(ctx).AutoMigrate(&model.PushHistory{}, &model.ComputeProject{}, &model.ComputeTarget{}, &model.ComputeDeployment{}, &model.ComputePreparation{})
	require.NoError(t, err)

	now := time.Now()
	twoHoursAgo := now.Add(-2 * time.Hour)

	records := []*model.Upload{
		{
			UserID: 1001, FileName: "old_file_1.jpg", FilePath: "uploads/old_1.jpg",
			FileSize: 1024, MimeType: "image/jpeg", Extension: "jpg", Hash: "hash1",
			Type: "attachment", Status: model.UploadStatusPending,
			CreatedAt: twoHoursAgo,
		},
		{
			UserID: 1001, FileName: "old_file_2.png", FilePath: "uploads/old_2.png",
			FileSize: 2048, MimeType: "image/png", Extension: "png", Hash: "hash2",
			Type: "attachment", Status: model.UploadStatusPending,
			CreatedAt: twoHoursAgo,
		},
		{
			UserID: 1001, FileName: "used_file.jpg", FilePath: "uploads/used.jpg",
			FileSize: 512, MimeType: "image/jpeg", Extension: "jpg", Hash: "hash3",
			Type: "attachment", Status: model.UploadStatusUsed,
			CreatedAt: twoHoursAgo,
		},
		{
			UserID: 1001, FileName: "recent_file.jpg", FilePath: "uploads/recent.jpg",
			FileSize: 256, MimeType: "image/jpeg", Extension: "jpg", Hash: "hash4",
			Type: "attachment", Status: model.UploadStatusPending,
			CreatedAt: now.Add(-10 * time.Minute),
		},
	}
	for _, r := range records {
		require.NoError(t, db.DB(ctx).Create(r).Error)
		require.NoError(t, applyUploadStatsAdd(ctx, r))
	}

	oldPush := &model.PushHistory{
		EventKey: "admin_login", Channel: "email", Target: "admin@test.com",
		Title: "Old Login", Content: "Old Content", Level: "INFO", Status: "success",
		CreatedAt: now.AddDate(0, 0, -10),
	}
	newPush := &model.PushHistory{
		EventKey: "admin_login", Channel: "lark", Target: "http://webhook.com",
		Title: "New Login", Content: "New Content", Level: "INFO", Status: "success",
		CreatedAt: now,
	}
	require.NoError(t, db.DB(ctx).Create(oldPush).Error)
	require.NoError(t, db.DB(ctx).Create(newPush).Error)

	oldTaskLog := &model.TaskExecution{
		TaskID: "old_low_frequency_task_log", TaskType: "low:frequency", TaskName: "低频任务",
		Status: model.TaskExecutionStatusSucceeded, CreatedAt: now.AddDate(0, 0, -31),
		UpdatedAt: now.AddDate(0, 0, -31), TriggeredBy: "system",
	}
	require.NoError(t, repository.CreateTaskExecution(ctx, oldTaskLog))

	handler := &SystemCleanupHandler{}
	result, err := handler.Execute(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, result)

	var pendingCount, deletedCount, usedCount int64
	db.DB(ctx).Model(&model.Upload{}).Where("status = ?", model.UploadStatusPending).Count(&pendingCount)
	db.DB(ctx).Model(&model.Upload{}).Where("status = ?", model.UploadStatusDeleted).Count(&deletedCount)
	db.DB(ctx).Model(&model.Upload{}).Where("status = ?", model.UploadStatusUsed).Count(&usedCount)
	assert.Equal(t, int64(1), pendingCount, "应只剩1条 pending 记录（最近的文件）")
	assert.Equal(t, int64(2), deletedCount, "应有2条被标记为 deleted")
	assert.Equal(t, int64(1), usedCount, "used 状态的文件不应受影响")
	assert.Equal(t, 0, deleteCount, "记录级 cleanup 不应调用 storage backend Delete")

	var totalStats model.UploadStat
	require.NoError(t, db.DB(ctx).
		Where("dimension = ? AND stat_key = ?", model.UploadStatDimensionTotal, "").
		First(&totalStats).Error)
	assert.Equal(t, int64(2), totalStats.FileCount, "cleanup 后统计只应保留 used 与最近 pending 记录")
	assert.Equal(t, int64(768), totalStats.FileSize, "cleanup 后统计大小应只扣减一次")

	// Second run must be idempotent for both uploads and stats.
	_, err = handler.Execute(ctx, nil)
	require.NoError(t, err)
	var statsAfterSecondRun model.UploadStat
	require.NoError(t, db.DB(ctx).
		Where("dimension = ? AND stat_key = ?", model.UploadStatDimensionTotal, "").
		First(&statsAfterSecondRun).Error)
	assert.Equal(t, totalStats.FileCount, statsAfterSecondRun.FileCount)
	assert.Equal(t, totalStats.FileSize, statsAfterSecondRun.FileSize)
	assert.Equal(t, 0, deleteCount)

	var pushCount int64
	db.DB(ctx).Model(&model.PushHistory{}).Count(&pushCount)
	assert.Equal(t, int64(1), pushCount)

	var remainingPush model.PushHistory
	require.NoError(t, db.DB(ctx).First(&remainingPush).Error)
	assert.Equal(t, "New Login", remainingPush.Title)

	var taskLogCount int64
	require.NoError(t, db.DB(ctx).Model(&model.TaskExecution{}).Where("task_id = ?", "old_low_frequency_task_log").Count(&taskLogCount).Error)
	assert.Equal(t, int64(0), taskLogCount)
}

func TestCleanupComputePackagesRetainsServingAndStagedVersions(t *testing.T) {
	conn, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)
	require.NoError(t, conn.AutoMigrate(&model.ComputeProject{}, &model.ComputeTarget{}, &model.ComputeDeployment{}, &model.ComputePreparation{}))
	ctx := t.Context()
	now := time.Now().UTC()
	old := now.Add(-2 * time.Minute)
	project := model.ComputeProject{Name: "application", OwnerUserID: 21}
	require.NoError(t, conn.Create(&project).Error)
	newVersion := func(id uint64, key string, targeted *time.Time) model.ComputeDeployment {
		t.Helper()
		upload := model.Upload{ID: id, UserID: project.OwnerUserID, FilePath: key, Status: model.UploadStatusUsed, Type: ReservedComputeDeploymentType, FileSize: 10}
		require.NoError(t, conn.Create(&upload).Error)
		require.NoError(t, applyUploadStatsAdd(ctx, &upload))
		deployment := model.ComputeDeployment{ProjectID: project.ID, UploadID: id, LastTargetedAt: targeted}
		require.NoError(t, conn.Create(&deployment).Error)
		return deployment
	}
	retired := newVersion(1, "compute/old", &old)
	serving := newVersion(2, "compute/serving", &old)
	desired := newVersion(3, "compute/target", &old)
	unused := newVersion(4, "compute/new", nil)
	shared := newVersion(5, "compute/shared", &old)
	grace := newVersion(6, "compute/recent", &now)
	require.NoError(t, conn.Create(&model.ComputeTarget{ProjectID: project.ID, DeploymentID: desired.ID, Revision: 2}).Error)
	ready := now.Add(20 * time.Second)
	require.NoError(t, conn.Create(&model.ComputePreparation{DeploymentID: serving.ID, ExecutorNodeID: 20, Serving: true, ReadyUntil: &ready}).Error)
	require.NoError(t, conn.Create(&model.Upload{ID: 7, UserID: 33, FilePath: "compute/shared", Status: model.UploadStatusUsed, Type: "generic"}).Error)
	var deleted []string
	t.Cleanup(objectstore.MockStorage(nil, nil, func(_ context.Context, key string) error {
		deleted = append(deleted, key)
		return nil
	}))
	previous := objectstore.IsEnabledFunc
	objectstore.IsEnabledFunc = func() bool { return true }
	objectstore.ResetCache()
	t.Cleanup(func() {
		objectstore.IsEnabledFunc = previous
		objectstore.ResetCache()
	})
	require.NoError(t, cleanupComputePackages(ctx, now))
	require.NoError(t, cleanupRetiredManagedObjects(ctx))
	require.NoError(t, cleanupComputePackages(ctx, now))
	require.NoError(t, cleanupRetiredManagedObjects(ctx))
	require.Equal(t, []string{"compute/old"}, deleted)
	for _, deployment := range []model.ComputeDeployment{retired, shared} {
		var stored model.ComputeDeployment
		require.NoError(t, conn.First(&stored, deployment.ID).Error)
		require.Zero(t, stored.UploadID)
	}
	for _, deployment := range []model.ComputeDeployment{serving, desired, unused, grace} {
		var stored model.ComputeDeployment
		require.NoError(t, conn.First(&stored, deployment.ID).Error)
		require.Equal(t, deployment.UploadID, stored.UploadID)
	}
}

func TestWarmImageCacheHandlerValidatePayload(t *testing.T) {
	tests := []struct {
		name        string
		payload     []byte
		wantQuality string
		wantErr     bool
	}{
		{
			name:        "normalizes quality",
			payload:     []byte(`{"quality":" HIGH "}`),
			wantQuality: imageQualityHigh,
		},
		{
			name:    "empty payload",
			wantErr: true,
		},
		{
			name:    "invalid json",
			payload: []byte(`{`),
			wantErr: true,
		},
		{
			name:    "origin is not a compressed quality",
			payload: []byte(`{"quality":"origin"}`),
			wantErr: true,
		},
		{
			name:    "unsupported quality",
			payload: []byte(`{"quality":"maximum"}`),
			wantErr: true,
		},
	}

	handler := &WarmImageCacheHandler{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotPayload, err := handler.ValidatePayload(tt.payload)
			if gotErr := err != nil; gotErr != tt.wantErr {
				t.Fatalf("ValidatePayload(%s) error = %v, want error presence = %t", tt.payload, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}

			var got WarmImageCachePayload
			if err := json.Unmarshal(gotPayload, &got); err != nil {
				t.Fatalf("json.Unmarshal(%s) returned error: %v", gotPayload, err)
			}
			if got.Quality != tt.wantQuality {
				t.Errorf("ValidatePayload(%s).Quality = %q, want %q", tt.payload, got.Quality, tt.wantQuality)
			}
		})
	}
}

func TestWarmImageCacheHandlerExecute(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	cache := diskcache.New(t.TempDir())
	origCacheGetter := getImageDiskCache
	getImageDiskCache = func() *diskcache.DiskCache { return cache }
	t.Cleanup(func() {
		getImageDiskCache = origCacheGetter
	})

	testDir := t.TempDir()
	ctx := context.Background()
	active := objectstore.DefaultConfig()
	active.Local.Root = testDir
	if err := objectstore.SaveActiveConfig(ctx, active); err != nil {
		t.Fatalf("SaveActiveConfig() returned error: %v", err)
	}

	firstPath := filepath.Join(testDir, "first.png")
	secondPath := filepath.Join(testDir, "second.jpg")
	writeTaskTestPNG(t, firstPath, color.RGBA{R: 255, A: 255})
	writeTaskTestPNG(t, secondPath, color.RGBA{G: 255, A: 255})

	records := []model.Upload{
		{
			ID: 4101, UserID: 1001, FileName: "first.png", FilePath: firstPath,
			MimeType: "image/png", Extension: "png", Status: model.UploadStatusUsed,
		},
		{
			ID: 4102, UserID: 1001, FileName: "second.jpg", FilePath: secondPath,
			MimeType: "application/octet-stream", Extension: "jpg", Status: model.UploadStatusPending,
		},
		{
			ID: 4103, UserID: 1001, FileName: "notes.txt", FilePath: filepath.Join(testDir, "notes.txt"),
			MimeType: "text/plain", Extension: "txt", Status: model.UploadStatusUsed,
		},
		{
			ID: 4104, UserID: 1001, FileName: "deleted.png", FilePath: firstPath,
			MimeType: "image/png", Extension: "png", Status: model.UploadStatusDeleted,
		},
	}
	for i := range records {
		if info, err := os.Stat(records[i].FilePath); err == nil {
			records[i].FileSize = info.Size()
		}
		if err := dbConn.Create(&records[i]).Error; err != nil {
			t.Fatalf("failed to create upload %d: %v", records[i].ID, err)
		}
	}

	handler := &WarmImageCacheHandler{}
	payload := []byte(`{"quality":"low"}`)

	result, err := handler.Execute(context.Background(), payload)
	if err != nil {
		t.Fatalf("Execute(%s) returned error: %v", payload, err)
	}
	if result == nil {
		t.Fatal("Execute() result = nil, want non-nil")
	}
	if result.Message != "Image cache warmup completed; processed 2, generated 2, hits 0, failed 0" {
		t.Errorf("Execute() message = %q, want generated summary", result.Message)
	}

	for i := range records[:2] {
		key := imageCompressionCacheKey(&records[i], imageQualityLow)
		got, err := cache.Get(key)
		if err != nil {
			t.Errorf("cache.Get(%q) returned error: %v", key, err)
			continue
		}
		if len(got) == 0 {
			t.Errorf("cache.Get(%q) returned empty WebP data", key)
		}
	}

	secondResult, err := handler.Execute(context.Background(), payload)
	if err != nil {
		t.Fatalf("second Execute(%s) returned error: %v", payload, err)
	}
	if secondResult.Message != "Image cache warmup completed; processed 2, generated 0, hits 2, failed 0" {
		t.Errorf("second Execute() message = %q, want cache-hit summary", secondResult.Message)
	}
}

func writeTaskTestPNG(t *testing.T, path string, fill color.RGBA) {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.Set(x, y, fill)
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode() returned error: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q) returned error: %v", path, err)
	}
}
