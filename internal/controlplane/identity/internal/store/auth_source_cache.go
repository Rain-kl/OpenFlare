// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/pkg/cache/ram"
	"github.com/redis/go-redis/v9"
)

const (
	authSourceActiveRedisKey      = "oauth:auth_sources:active"
	authSourceByNameRedisKeyFmt   = "oauth:auth_sources:by_name:%s"
	authSourceByNameRedisPattern  = "oauth:auth_sources:by_name:*"
	authSourceActiveRAMKey        = "active"
	authSourceCacheTTL            = time.Hour
	authSourceRAMMaximumSize      = 64
	authSourceInvalidationChannel = "oauth:auth_source_invalidation"
)

// authSourceRedisRecord persists full auth source credentials in Redis.
type authSourceRedisRecord struct {
	ID                     uint64    `json:"id"`
	Name                   string    `json:"name"`
	Type                   string    `json:"type"`
	DisplayName            string    `json:"display_name"`
	IsActive               bool      `json:"is_active"`
	ClientID               string    `json:"client_id"`
	ClientSecret           string    `json:"client_secret"`
	OpenIDDiscoveryURL     string    `json:"openid_discovery_url"`
	Scopes                 string    `json:"scopes"`
	IconURL                string    `json:"icon_url"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"updated_at"`
	ClientSecretConfigured bool      `json:"client_secret_configured"`
}

const authSourceSubscribeTimeout = 2 * time.Second

var (
	authSourceActiveRAM = ram.MustNew[string, []AuthSource](ram.Options{MaximumSize: authSourceRAMMaximumSize})
	authSourceByNameRAM = ram.MustNew[string, AuthSource](ram.Options{MaximumSize: authSourceRAMMaximumSize})
	authSourceListener  = db.NewPubSubListener(
		[]string{authSourceInvalidationChannel},
		authSourceSubscribeTimeout,
		func(_ context.Context, _ *redis.Message) {
			authSourceActiveRAM.InvalidateAll()
			authSourceByNameRAM.InvalidateAll()
		},
	)
)

func cloneAuthSources(sources []AuthSource) []AuthSource {
	if len(sources) == 0 {
		return nil
	}
	cloned := make([]AuthSource, len(sources))
	copy(cloned, sources)
	return cloned
}

func cloneAuthSource(source AuthSource) AuthSource {
	return source
}

func normalizeAuthSourceName(name string) string {
	return strings.TrimSpace(strings.ToLower(name))
}

func authSourceByNameRedisKey(name string) string {
	return fmt.Sprintf(authSourceByNameRedisKeyFmt, normalizeAuthSourceName(name))
}

func authSourceToRedisRecord(source AuthSource) authSourceRedisRecord {
	return authSourceRedisRecord(source)
}

func redisRecordToAuthSource(record authSourceRedisRecord) AuthSource {
	return AuthSource(record)
}

func ensureAuthSourceCacheListener(ctx context.Context) {
	authSourceListener.Ensure(ctx)
}

func publishAuthSourceRAMInvalidation(ctx context.Context) {
	_ = db.PublishInvalidation(ctx, authSourceInvalidationChannel, "reset")
}

func populateActiveAuthSourceCache(ctx context.Context, sources []AuthSource) {
	cloned := cloneAuthSources(sources)
	authSourceActiveRAM.Set(authSourceActiveRAMKey, cloned)
	if db.Redis != nil {
		_ = db.SetJSON(ctx, authSourceActiveRedisKey, cloned, authSourceCacheTTL)
	}
}

func populateAuthSourceByNameCache(ctx context.Context, name string, source *AuthSource) {
	if source == nil {
		return
	}
	cloned := cloneAuthSource(*source)
	authSourceByNameRAM.Set(normalizeAuthSourceName(name), cloned)
	if db.Redis != nil {
		record := authSourceToRedisRecord(cloned)
		_ = db.SetJSON(ctx, authSourceByNameRedisKey(name), record, authSourceCacheTTL)
	}
}

// GetActiveAuthSourcesCached returns active auth sources from RAM, Redis, or the database.
func GetActiveAuthSourcesCached(ctx context.Context) ([]AuthSource, error) {
	ensureAuthSourceCacheListener(ctx)

	if sources, ok := authSourceActiveRAM.GetIfPresent(authSourceActiveRAMKey); ok {
		return cloneAuthSources(sources), nil
	}

	if db.Redis != nil {
		var sources []AuthSource
		if err := db.GetJSON(ctx, authSourceActiveRedisKey, &sources); err == nil {
			populateActiveAuthSourceCache(ctx, sources)
			return cloneAuthSources(sources), nil
		}
	}

	sources, err := GetActiveAuthSources(ctx)
	if err != nil {
		return nil, err
	}
	populateActiveAuthSourceCache(ctx, sources)
	return cloneAuthSources(sources), nil
}

// GetAuthSourceByNameCached returns an auth source by name from RAM, Redis, or the database.
func GetAuthSourceByNameCached(ctx context.Context, name string) (*AuthSource, error) {
	ensureAuthSourceCacheListener(ctx)

	normalized := normalizeAuthSourceName(name)
	if normalized == "" {
		return GetAuthSourceByName(ctx, name)
	}

	if source, ok := authSourceByNameRAM.GetIfPresent(normalized); ok {
		cloned := cloneAuthSource(source)
		return &cloned, nil
	}

	if db.Redis != nil {
		var record authSourceRedisRecord
		if err := db.GetJSON(ctx, authSourceByNameRedisKey(name), &record); err == nil {
			source := redisRecordToAuthSource(record)
			populateAuthSourceByNameCache(ctx, name, &source)
			cloned := cloneAuthSource(source)
			return &cloned, nil
		}
	}

	source, err := GetAuthSourceByName(ctx, name)
	if err != nil {
		return nil, err
	}
	populateAuthSourceByNameCache(ctx, name, source)
	cloned := cloneAuthSource(*source)
	return &cloned, nil
}

// InvalidateAuthSourceCache clears active and per-name auth source caches from RAM and Redis.
func InvalidateAuthSourceCache(ctx context.Context) error {
	ensureAuthSourceCacheListener(ctx)

	authSourceActiveRAM.InvalidateAll()
	authSourceByNameRAM.InvalidateAll()

	if db.Redis == nil {
		return nil
	}

	if err := db.Redis.Del(ctx, db.PrefixedKey(authSourceActiveRedisKey)).Err(); err != nil {
		return err
	}

	pattern := db.PrefixedKey(authSourceByNameRedisPattern)
	iter := db.Redis.Scan(ctx, 0, pattern, 0).Iterator()
	var keys []string
	for iter.Next(ctx) {
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil {
		return err
	}
	if len(keys) > 0 {
		if err := db.Redis.Del(ctx, keys...).Err(); err != nil {
			return err
		}
	}

	publishAuthSourceRAMInvalidation(ctx)
	return nil
}

// StopAuthSourceCacheListener stops the Redis Pub/Sub subscription listener and resets the start guard.
func StopAuthSourceCacheListener() {
	authSourceListener.Stop()
}

// ResetAuthSourceRAMCacheForTest clears only the process-local RAM cache.
func ResetAuthSourceRAMCacheForTest() {
	authSourceActiveRAM.InvalidateAll()
	authSourceByNameRAM.InvalidateAll()
}
