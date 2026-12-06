// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"

	"gorm.io/gorm"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
)

func TestApplyUploadStatsDeltaTxWithinTransaction(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()

	upload := &model.Upload{
		ID:        42002,
		FileSize:  256,
		MimeType:  "image/jpeg",
		Extension: "jpg",
		Type:      "avatar",
		Status:    model.UploadStatusUsed,
		CreatedAt: time.Now(),
	}

	if err := store.RunInTransaction(ctx, func(tx *gorm.DB) error {
		return applyUploadStatsDeltaTx(tx, upload, 1)
	}); err != nil {
		t.Fatalf("applyUploadStatsDeltaTx returned error: %v", err)
	}

	stats, err := loadUploadStatsSnapshot(ctx)
	if err != nil {
		t.Fatalf("loadUploadStatsSnapshot returned error: %v", err)
	}
	if stats.TotalCount != 1 || stats.TotalSize != 256 {
		t.Fatalf("unexpected total stats: count=%d size=%d", stats.TotalCount, stats.TotalSize)
	}
}

func TestApplyUploadStatsAddAndRemove(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()

	upload := &model.Upload{
		ID:        42001,
		FileSize:  128,
		MimeType:  "image/png",
		Extension: "png",
		Type:      "avatar",
		Status:    model.UploadStatusUsed,
		CreatedAt: time.Now(),
	}
	if err := applyUploadStatsAdd(ctx, upload); err != nil {
		t.Fatalf("applyUploadStatsAdd returned error: %v", err)
	}

	stats, err := loadUploadStatsSnapshot(ctx)
	if err != nil {
		t.Fatalf("loadUploadStatsSnapshot returned error: %v", err)
	}
	if stats.TotalCount != 1 || stats.TotalSize != 128 {
		t.Fatalf("unexpected total stats: count=%d size=%d", stats.TotalCount, stats.TotalSize)
	}

	if err := applyUploadStatsRemove(ctx, upload); err != nil {
		t.Fatalf("applyUploadStatsRemove returned error: %v", err)
	}

	stats, err = loadUploadStatsSnapshot(ctx)
	if err != nil {
		t.Fatalf("loadUploadStatsSnapshot after remove returned error: %v", err)
	}
	if stats.TotalCount != 0 || stats.TotalSize != 0 {
		t.Fatalf("expected zeroed total stats, got count=%d size=%d", stats.TotalCount, stats.TotalSize)
	}
}

type uploadStatsSnapshot struct {
	TotalCount int64
	TotalSize  int64
}

func applyUploadStatsAdd(ctx context.Context, upload *model.Upload) error {
	return applyUploadStatsDeltaForTest(ctx, upload, 1)
}

func applyUploadStatsRemove(ctx context.Context, upload *model.Upload) error {
	return applyUploadStatsDeltaForTest(ctx, upload, -1)
}

func applyUploadStatsDeltaForTest(ctx context.Context, upload *model.Upload, sign int64) error {
	if upload == nil || !isActiveUploadStatus(upload.Status) {
		return nil
	}
	return store.RunInTransaction(ctx, func(tx *gorm.DB) error {
		return applyUploadStatsDeltaTx(tx, upload, sign)
	})
}

func loadUploadStatsSnapshot(ctx context.Context) (uploadStatsSnapshot, error) {
	rows, err := store.ListUploadStatsByDimension(ctx, model.UploadStatDimensionTotal)
	if err != nil {
		return uploadStatsSnapshot{}, err
	}
	if len(rows) == 0 {
		return uploadStatsSnapshot{}, nil
	}
	return uploadStatsSnapshot{
		TotalCount: rows[0].FileCount,
		TotalSize:  rows[0].FileSize,
	}, nil
}
