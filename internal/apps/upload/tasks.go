// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

const (
	// WarmImageCacheTask 图片压缩缓存预热任务标识
	WarmImageCacheTask = "upload:warm_image_cache"
	// TaskTypeWarmImageCache 图片压缩缓存预热管理类型
	TaskTypeWarmImageCache = "warm_image_cache"
)

var warmImageCacheMu sync.Mutex

// WarmImageCacheMeta represents the image cache warmup task metadata.
var WarmImageCacheMeta = task.TaskMeta{
	Type:         TaskTypeWarmImageCache,
	AsynqTask:    WarmImageCacheTask,
	Name:         "Warm up compressed image cache",
	Description:  "Sequentially convert managed images to WebP at the specified quality and store them in permanent cache",
	SupportsTime: false,
	MaxRetry:     task.DefaultMaxRetry,
	Queue:        task.QueueDefault,
	Retryable:    true,
	Params: []task.TaskParam{
		{
			Name:        "quality",
			Label:       "Image quality",
			Type:        "string",
			Required:    true,
			Placeholder: "low / medium / high",
			Description: "WebP compression quality; must be low, medium or high",
		},
	},
}

// WarmImageCachePayload is the image cache warmup task payload.
type WarmImageCachePayload struct {
	Quality string `json:"quality"`
}

// WarmImageCacheHandler serially warms compressed image cache entries.
type WarmImageCacheHandler struct{}

var (
	_ task.TaskHandler      = (*WarmImageCacheHandler)(nil)
	_ task.PayloadValidator = (*WarmImageCacheHandler)(nil)
)

// ValidatePayload validates and normalizes image cache warmup parameters.
func (h *WarmImageCacheHandler) ValidatePayload(payload []byte) ([]byte, error) {
	if len(payload) == 0 {
		return nil, errors.New(errImageCacheWarmupPayloadRequired)
	}

	var req WarmImageCachePayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf(errInvalidImageCacheWarmupPayload, err)
	}

	req.Quality = strings.ToLower(strings.TrimSpace(req.Quality))
	if req.Quality != imageQualityLow &&
		req.Quality != imageQualityMedium &&
		req.Quality != imageQualityHigh {
		return nil, errors.New(errInvalidImageCacheWarmupQuality)
	}

	return json.Marshal(req)
}

type warmupCounters struct {
	processed int
	cached    int
	generated int
	failed    int
}

// Execute serially converts all managed images to WebP cache entries.
func (h *WarmImageCacheHandler) Execute(ctx context.Context, payload []byte) (*task.TaskResult, error) {
	normalizedPayload, err := h.ValidatePayload(payload)
	if err != nil {
		task.AppendLog(ctx, "Invalid image cache warmup parameters: %v", err)
		return nil, err
	}

	var req WarmImageCachePayload
	if err := json.Unmarshal(normalizedPayload, &req); err != nil {
		return nil, fmt.Errorf(errParseImageCacheWarmupPayload, err)
	}

	task.AppendLog(ctx, "Waiting for image cache warmup lock, quality: %s", req.Quality)
	warmImageCacheMu.Lock()
	defer warmImageCacheMu.Unlock()

	const batchSize = 50
	var lastID uint64
	var totals warmupCounters

	task.AppendLog(ctx, "Starting sequential compressed image cache warmup, quality: %s, batch size: %d", req.Quality, batchSize)

	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("image cache warmup canceled: %w", err)
		}

		uploads, err := store.ListActiveImageUploadsAfterID(ctx, lastID, batchSize)
		if err != nil {
			task.AppendLog(ctx, "Failed to query image upload records: %v", err)
			return nil, fmt.Errorf(errQueryImagesForCacheWarmup, err)
		}
		if len(uploads) == 0 {
			break
		}

		nextID, err := warmImageCacheBatch(ctx, uploads, req.Quality, &totals)
		if err != nil {
			return nil, err
		}
		lastID = nextID
	}

	msg := fmt.Sprintf(
		"Image cache warmup completed; processed %d, generated %d, hits %d, failed %d",
		totals.processed,
		totals.generated,
		totals.cached,
		totals.failed,
	)
	task.AppendLog(ctx, "%s", msg)
	return &task.TaskResult{Message: msg}, nil
}

func warmImageCacheBatch(
	ctx context.Context,
	uploads []model.Upload,
	quality string,
	totals *warmupCounters,
) (uint64, error) {
	const maxFailureLogs = 5
	var lastID uint64
	var batch warmupCounters

	for i := range uploads {
		if err := ctx.Err(); err != nil {
			return lastID, fmt.Errorf("image cache warmup canceled: %w", err)
		}

		upload := &uploads[i]
		totals.processed++
		lastID = upload.ID

		_, cacheHit, err := ensureCompressedImageCache(ctx, upload, quality)
		if err != nil {
			totals.failed++
			batch.failed++
			if totals.failed <= maxFailureLogs {
				task.AppendLog(ctx, "Failed to process image [ID:%d]: %v", upload.ID, err)
			}
			continue
		}
		if cacheHit {
			totals.cached++
			batch.cached++
			continue
		}
		totals.generated++
		batch.generated++
	}

	task.AppendLog(
		ctx,
		"Batch completed, last ID: %d, generated: %d, hits: %d, failed: %d",
		lastID,
		batch.generated,
		batch.cached,
		batch.failed,
	)
	return lastID, nil
}

// RegisterTasks registers upload domain async task handlers and metadata.
func RegisterTasks() {
	task.RegisterAll(
		task.Definition{Type: StorageMigrationTask, Handler: &MigrationHandler{}, Meta: StorageMigrationMeta},
		task.Definition{Type: SystemCleanupTask, Handler: &SystemCleanupHandler{}, Meta: SystemCleanupMeta},
		task.Definition{Type: WarmImageCacheTask, Handler: &WarmImageCacheHandler{}, Meta: WarmImageCacheMeta},
		task.Definition{Type: RebuildUploadStatsTask, Handler: &RebuildUploadStatsHandler{}, Meta: RebuildUploadStatsMeta},
	)
}
