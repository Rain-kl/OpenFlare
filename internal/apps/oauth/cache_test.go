// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
	"github.com/stretchr/testify/require"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

func setupOauthCacheTest(t *testing.T) (*miniredis.Miniredis, func()) {
	t.Helper()

	miniRedis, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to start miniredis: %v", err)
	}

	db.Redis = redis.NewClient(&redis.Options{
		Addr: miniRedis.Addr(),
		MaintNotificationsConfig: &maintnotifications.Config{
			Mode: maintnotifications.ModeDisabled,
		},
	})

	ResetOauthRAMCacheForTest()

	cleanup := func() {
		StopOauthCacheListener()
		ResetOauthRAMCacheForTest()
		db.Redis.Close()
		miniRedis.Close()
		db.Redis = nil
	}
	return miniRedis, cleanup
}

func TestUserCache_GetSetInvalidate(t *testing.T) {
	_, cleanup := setupOauthCacheTest(t)
	defer cleanup()
	ctx := context.Background()

	userID := uint64(789)
	user := &identity.User{
		ID:       userID,
		Username: "testuser",
		Email:    "test@example.com",
	}

	// 1. Get from empty cache -> miss
	_, err := GetCachedUser(ctx, userID)
	if err == nil {
		t.Fatal("expected cache miss for un-cached user")
	}

	// 2. Set to cache
	SetCachedUser(ctx, userID, user)

	// 3. Get from cache -> hit
	cached, err := GetCachedUser(ctx, userID)
	if err != nil {
		t.Fatalf("GetCachedUser() failed: %v", err)
	}
	if cached.ID != user.ID || cached.Username != user.Username {
		t.Fatalf("expected cached user %+v, got %+v", user, cached)
	}

	// 4. Invalidate cache
	InvalidateCachedUser(ctx, userID)

	// 5. Get from cache -> miss
	_, err = GetCachedUser(ctx, userID)
	if err == nil {
		t.Fatal("expected cache miss after invalidation")
	}
}

func TestOauthCache_PubSubInvalidation(t *testing.T) {
	mini, cleanup := setupOauthCacheTest(t)
	defer cleanup()
	ctx := context.Background()

	userID := uint64(333)
	user := &identity.User{
		ID:       userID,
		Username: "pubsubuser",
	}

	// Set caches so they are stored in RAM
	SetCachedUser(ctx, userID, user)

	// Verify they are cached
	if _, ok := userRAM.GetIfPresent(userID); !ok {
		t.Fatal("expected user to be in RAM cache")
	}

	channel := db.PrefixedKey(oauthUserInvalidationChannel)
	require.Eventually(t, func() bool { return mini.PubSubNumSub(channel)[channel] == 1 }, time.Second, time.Millisecond)

	// Publish invalidation messages directly to simulate peer node invalidation
	if err := db.Redis.Publish(ctx, channel, "333").Err(); err != nil {
		t.Fatalf("publish user invalidation error: %v", err)
	}

	// Wait for background pubsub handlers to process messages
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		_, userOk := userRAM.GetIfPresent(userID)
		if !userOk {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, ok := userRAM.GetIfPresent(userID); ok {
		t.Fatal("expected user RAM cache to be invalidated by Pub/Sub")
	}
}

func TestOauthCache_PubSubResetAll(t *testing.T) {
	mini, cleanup := setupOauthCacheTest(t)
	defer cleanup()
	ctx := context.Background()

	userID := uint64(666)
	user := &identity.User{
		ID:       userID,
		Username: "resetuser",
	}

	SetCachedUser(ctx, userID, user)

	channel := db.PrefixedKey(oauthUserInvalidationChannel)
	require.Eventually(t, func() bool { return mini.PubSubNumSub(channel)[channel] == 1 }, time.Second, time.Millisecond)

	// Publish dynamic reset/wildcard to clear all
	if err := db.Redis.Publish(ctx, channel, "reset").Err(); err != nil {
		t.Fatalf("publish user reset error: %v", err)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		_, userOk := userRAM.GetIfPresent(userID)
		if !userOk {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, ok := userRAM.GetIfPresent(userID); ok {
		t.Fatal("expected user RAM cache to be fully cleared by 'reset'")
	}
}
