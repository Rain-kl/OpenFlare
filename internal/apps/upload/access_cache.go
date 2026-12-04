// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package upload

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

const fileAccessInvalidationChannel = "upload:file_access_invalidation"

type ttlSnapshotCache[T any] struct {
	mu        sync.RWMutex
	value     T
	valid     bool
	checkedAt time.Time
	ttl       time.Duration
}

func newTTLSnapshotCache[T any](ttl time.Duration) *ttlSnapshotCache[T] {
	return &ttlSnapshotCache[T]{ttl: ttl}
}

func (c *ttlSnapshotCache[T]) get(ctx context.Context, load func(context.Context) T) T {
	c.mu.RLock()
	if c.valid && time.Since(c.checkedAt) < c.ttl {
		val := c.value
		c.mu.RUnlock()
		return val
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.valid && time.Since(c.checkedAt) < c.ttl {
		return c.value
	}

	c.value = load(ctx)
	c.valid = true
	c.checkedAt = time.Now()
	return c.value
}

func (c *ttlSnapshotCache[T]) reset() {
	c.mu.Lock()
	var zero T
	c.value = zero
	c.valid = false
	c.mu.Unlock()
}

type migrationAccessState struct {
	ReadOnly  bool
	Target    objectstore.Config
	HasTarget bool
	TargetErr error
	LoadErr   error
}

var (
	accessListenerMu     sync.Mutex
	accessListenerOnce   sync.Once
	accessListenerCtx    context.Context
	accessListenerCancel context.CancelFunc
	accessListenerDone   chan struct{}

	fileAccessWhitelistCache = newTTLSnapshotCache[map[string]struct{}](accessCacheTTL)
	migrationAccessCache     = newTTLSnapshotCache[migrationAccessState](accessCacheTTL)
)

// ResetAccessCaches clears in-process upload access caches.
func ResetAccessCaches() {
	migrationAccessCache.reset()
	fileAccessWhitelistCache.reset()
}

// PublishAccessCacheInvalidation broadcasts upload access cache eviction to all nodes.
func PublishAccessCacheInvalidation(ctx context.Context) {
	if db.Redis == nil {
		return
	}
	if err := db.Redis.Publish(ctx, fileAccessInvalidationChannel, "reset").Err(); err != nil {
		logger.WarnF(ctx, "Failed to publish upload access cache invalidation: %v", err)
	}
}

func ensureAccessCacheListener() {
	if db.Redis == nil {
		return
	}
	accessListenerOnce.Do(startAccessCacheInvalidationListener)
}

func startAccessCacheInvalidationListener() {
	redisClient := db.Redis
	if redisClient == nil {
		return
	}

	accessListenerMu.Lock()
	accessListenerCtx, accessListenerCancel = context.WithCancel(context.Background())
	ctx := accessListenerCtx
	done := make(chan struct{})
	accessListenerDone = done
	accessListenerMu.Unlock()

	util.Go(func() {
		defer close(done)
		pubsub := redisClient.Subscribe(
			ctx,
			objectstore.ConfigInvalidationChannel,
			fileAccessInvalidationChannel,
		)
		defer func() {
			_ = pubsub.Close()
		}()

		util.Go(func() {
			<-ctx.Done()
			_ = pubsub.Close()
		})

		for range pubsub.Channel() {
			ResetAccessCaches()
		}
	})
}

// StopAccessCacheListener stops the Redis Pub/Sub subscription listener and resets the sync.Once guard.
func StopAccessCacheListener() {
	accessListenerMu.Lock()
	cancel := accessListenerCancel
	done := accessListenerDone
	accessListenerCancel = nil
	accessListenerDone = nil
	accessListenerMu.Unlock()

	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
	accessListenerOnce = sync.Once{}
}

func isFilePublic(ctx context.Context, uploadType string) bool {
	whitelist := loadFileAccessWhitelist(ctx)
	_, ok := whitelist[strings.ToLower(uploadType)]
	return ok
}

func loadFileAccessWhitelist(ctx context.Context) map[string]struct{} {
	ensureAccessCacheListener()
	return fileAccessWhitelistCache.get(ctx, fetchFileAccessWhitelist)
}

func fetchFileAccessWhitelist(ctx context.Context) map[string]struct{} {
	whitelist := parseFileAccessWhitelist(ctx)
	types := make(map[string]struct{}, len(whitelist))
	for _, item := range whitelist {
		types[strings.ToLower(item)] = struct{}{}
	}
	return types
}

func parseFileAccessWhitelist(ctx context.Context) []string {
	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyFileAccessWhitelist)
	if err != nil || sc.Value == "" {
		return []string{defaultPublicUploadType}
	}

	var whitelist []string
	if err := json.Unmarshal([]byte(sc.Value), &whitelist); err == nil && len(whitelist) > 0 {
		return whitelist
	}

	whitelist = parseCommaSeparatedWhitelist(sc.Value)
	if len(whitelist) == 0 {
		return []string{defaultPublicUploadType}
	}
	return whitelist
}

func parseCommaSeparatedWhitelist(value string) []string {
	parts := strings.Split(value, ",")
	whitelist := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			whitelist = append(whitelist, part)
		}
	}
	return whitelist
}

func loadMigrationAccessState(ctx context.Context) migrationAccessState {
	ensureAccessCacheListener()
	return migrationAccessCache.get(ctx, buildMigrationAccessState)
}

func buildMigrationAccessState(ctx context.Context) migrationAccessState {
	execution, ok, err := latestMigrationExecution(ctx)
	if err != nil {
		return migrationAccessState{LoadErr: err, ReadOnly: true}
	}
	if !ok {
		return migrationAccessState{}
	}

	state := migrationAccessState{
		ReadOnly: execution.Status != model.TaskExecutionStatusSucceeded,
	}
	if execution.Status == model.TaskExecutionStatusSucceeded {
		return state
	}

	target, err := parseMigrationTargetConfig(ctx, []byte(execution.Payload))
	if err != nil {
		state.TargetErr = err
		return state
	}

	state.Target = target
	state.HasTarget = true
	return state
}
