// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity/internal/store"
)

// GetActiveAuthSourcesCached returns active auth sources from RAM, Redis, or the database.
func GetActiveAuthSourcesCached(ctx context.Context) ([]AuthSource, error) {
	return store.GetActiveAuthSourcesCached(ctx)
}

// GetAuthSourceByNameCached returns an auth source by name from RAM, Redis, or the database.
func GetAuthSourceByNameCached(ctx context.Context, name string) (*AuthSource, error) {
	return store.GetAuthSourceByNameCached(ctx, name)
}

// InvalidateAuthSourceCache clears active and per-name auth source caches from RAM and Redis.
func InvalidateAuthSourceCache(ctx context.Context) error {
	return store.InvalidateAuthSourceCache(ctx)
}

// StopAuthSourceCacheListener stops the Redis Pub/Sub subscription listener and resets the sync.Once guard.
func StopAuthSourceCacheListener() {
	store.StopAuthSourceCacheListener()
}

// ResetAuthSourceRAMCacheForTest clears only the process-local RAM cache.
func ResetAuthSourceRAMCacheForTest() {
	store.ResetAuthSourceRAMCacheForTest()
}
