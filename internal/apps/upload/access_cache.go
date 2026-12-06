// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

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
	"github.com/redis/go-redis/v9"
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
	accessListener = db.NewPubSubListener(
		[]string{objectstore.ConfigInvalidationChannel, fileAccessInvalidationChannel},
		0,
		func(_ context.Context, _ *redis.Message) {
			ResetAccessCaches()
		},
	)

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
	if err := db.PublishInvalidation(ctx, fileAccessInvalidationChannel, "reset"); err != nil {
		logger.WarnF(ctx, "Failed to publish upload access cache invalidation: %v", err)
	}
}

func ensureAccessCacheListener(ctx context.Context) {
	accessListener.Ensure(ctx)
}

// StopAccessCacheListener stops the Redis Pub/Sub subscription listener and resets the start guard.
func StopAccessCacheListener() {
	accessListener.Stop()
}

func isFilePublic(ctx context.Context, uploadType string) bool {
	whitelist := loadFileAccessWhitelist(ctx)
	_, ok := whitelist[strings.ToLower(uploadType)]
	return ok
}

func loadFileAccessWhitelist(ctx context.Context) map[string]struct{} {
	ensureAccessCacheListener(ctx)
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
	ensureAccessCacheListener(ctx)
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
