// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package upload

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/cache/ram"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

const (
	uploadMetaRedisCacheTTL    = 30 * 60 // seconds
	uploadMetaRAMMaximumSize   = 4096
	uploadMetaInvalidationChan = "upload:meta_invalidation"
)

type uploadMetaInvalidationMessage struct {
	ID uint64 `json:"id"`
}

var (
	uploadMetaRAM            = ram.MustNew[uint64, model.Upload](ram.Options{MaximumSize: uploadMetaRAMMaximumSize})
	uploadMetaListenerMu     sync.Mutex
	uploadMetaListenerOnce   sync.Once
	uploadMetaListenerCancel context.CancelFunc
	uploadMetaListenerDone   chan struct{}
)

func uploadMetaRedisKey(id uint64) string {
	return fmt.Sprintf("upload:meta:%d", id)
}

func cloneUpload(upload model.Upload) model.Upload {
	return upload
}

func ensureUploadMetaCacheListener() {
	if db.Redis == nil {
		return
	}
	uploadMetaListenerOnce.Do(startUploadMetaCacheInvalidationListener)
}

func startUploadMetaCacheInvalidationListener() {
	redisClient := db.Redis
	if redisClient == nil {
		return
	}

	uploadMetaListenerMu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	uploadMetaListenerCancel = cancel
	done := make(chan struct{})
	uploadMetaListenerDone = done
	uploadMetaListenerMu.Unlock()

	util.Go(func() {
		defer close(done)
		pubsub := redisClient.Subscribe(ctx, uploadMetaInvalidationChan)
		defer func() {
			_ = pubsub.Close()
		}()

		util.Go(func() {
			<-ctx.Done()
			_ = pubsub.Close()
		})

		for msg := range pubsub.Channel() {
			var payload uploadMetaInvalidationMessage
			if err := json.Unmarshal([]byte(msg.Payload), &payload); err != nil || payload.ID == 0 {
				uploadMetaRAM.InvalidateAll()
				continue
			}
			uploadMetaRAM.Invalidate(payload.ID)
		}
	})
}

func publishUploadMetaRAMInvalidation(ctx context.Context, id uint64) {
	if db.Redis == nil {
		return
	}
	payload, err := json.Marshal(uploadMetaInvalidationMessage{ID: id})
	if err != nil {
		logger.WarnF(ctx, "Failed to marshal upload metadata invalidation for %d: %v", id, err)
		return
	}
	if err := db.Redis.Publish(ctx, uploadMetaInvalidationChan, payload).Err(); err != nil {
		logger.WarnF(ctx, "Failed to publish upload metadata invalidation for %d: %v", id, err)
	}
}

// GetUploadByID loads upload metadata from RAM, Redis, or the database.
func GetUploadByID(ctx context.Context, id uint64) (model.Upload, error) {
	ensureUploadMetaCacheListener()

	if upload, ok := uploadMetaRAM.GetIfPresent(id); ok {
		return cloneUpload(upload), nil
	}

	key := uploadMetaRedisKey(id)
	if db.Redis != nil {
		var upload model.Upload
		if err := db.GetJSON(ctx, key, &upload); err == nil {
			uploadMetaRAM.Set(id, cloneUpload(upload))
			return upload, nil
		}
	}

	upload, err := store.GetCacheableUploadByID(ctx, id)
	if err != nil {
		return model.Upload{}, err
	}

	SetUploadMetaCache(ctx, &upload)
	return upload, nil
}

// SetUploadMetaCache populates RAM and Redis upload metadata caches.
func SetUploadMetaCache(ctx context.Context, upload *model.Upload) {
	ensureUploadMetaCacheListener()

	if upload == nil {
		return
	}

	cloned := cloneUpload(*upload)
	uploadMetaRAM.Set(upload.ID, cloned)
	if db.Redis != nil {
		if err := db.SetJSON(ctx, uploadMetaRedisKey(upload.ID), cloned, uploadMetaRedisCacheTTL); err != nil {
			logger.WarnF(ctx, "Failed to write upload metadata cache in Redis for %d: %v", upload.ID, err)
		}
	}
}

// InvalidateUploadMetaCache clears RAM and Redis upload metadata caches and notifies peer nodes.
func InvalidateUploadMetaCache(ctx context.Context, id uint64) {
	ensureUploadMetaCacheListener()

	uploadMetaRAM.Invalidate(id)
	if db.Redis != nil {
		if err := db.Redis.Del(ctx, db.PrefixedKey(uploadMetaRedisKey(id))).Err(); err != nil {
			logger.WarnF(ctx, "Failed to delete upload metadata cache in Redis for %d: %v", id, err)
		}
		publishUploadMetaRAMInvalidation(ctx, id)
	}
}

// ResetUploadMetaCacheForTest clears the in-process upload metadata RAM cache.
func ResetUploadMetaCacheForTest() {
	uploadMetaRAM.InvalidateAll()
}

// StopUploadMetaCacheListener stops the Redis Pub/Sub subscription listener and resets the sync.Once guard.
func StopUploadMetaCacheListener() {
	uploadMetaListenerMu.Lock()
	cancel := uploadMetaListenerCancel
	done := uploadMetaListenerDone
	uploadMetaListenerCancel = nil
	uploadMetaListenerDone = nil
	uploadMetaListenerMu.Unlock()

	if cancel != nil {
		cancel()
		if done != nil {
			<-done // 等待 goroutine 退出，保证之后置空 db.Redis 不再竞争
		}
	}
	uploadMetaListenerOnce = sync.Once{}
}
