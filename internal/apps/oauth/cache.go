// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package oauth

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/pkg/cache/ram"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"github.com/redis/go-redis/v9"
)

const (
	userCacheTTL                 = 5 * time.Minute
	oauthUserInvalidationChannel = "oauth:user_invalidation"
)

var (
	errCacheMiss = errors.New("cache miss")
	userRAM      = ram.MustNew[uint64, *identity.User](ram.Options{MaximumSize: 2048})

	userCacheListenerMu sync.Mutex
	userCachePubSub     *redis.PubSub
	userCacheDone       chan struct{}
)

func ensureUserCacheListener(ctx context.Context) {
	userCacheListenerMu.Lock()
	defer userCacheListenerMu.Unlock()
	if db.Redis == nil || userCachePubSub != nil {
		return
	}
	pubsub := db.Redis.Subscribe(context.WithoutCancel(ctx), db.PrefixedKey(oauthUserInvalidationChannel))
	done := make(chan struct{})
	userCachePubSub, userCacheDone = pubsub, done
	util.Go(func() {
		defer close(done)
		for msg := range pubsub.Channel() {
			if msg.Payload == "" || msg.Payload == "*" || msg.Payload == "reset" {
				userRAM.InvalidateAll()
			} else if id, err := strconv.ParseUint(msg.Payload, 10, 64); err == nil {
				userRAM.Invalidate(id)
			}
		}
	})
}

func userCacheKey(userID uint64) string {
	return "oauth:user:" + strconv.FormatUint(userID, 10)
}

// GetCachedUser returns a cached account for session authentication.
func GetCachedUser(ctx context.Context, userID uint64) (*identity.User, error) {
	ensureUserCacheListener(ctx)
	if user, ok := userRAM.GetIfPresent(userID); ok {
		return user, nil
	}
	if db.Redis != nil {
		var user identity.User
		key := userCacheKey(userID)
		if err := db.GetJSON(ctx, key, &user); err == nil {
			userRAM.Set(userID, &user)
			return &user, nil
		} else if !errors.Is(err, redis.Nil) {
			logger.WarnF(ctx, "[OAuthCache] Redis read failed for %s: %v", key, err)
		}
	}
	return nil, errCacheMiss
}

// SetCachedUser fills the account cache.
func SetCachedUser(ctx context.Context, userID uint64, user *identity.User) {
	ensureUserCacheListener(ctx)
	userRAM.Set(userID, user)
	if db.Redis != nil {
		if err := db.SetJSON(ctx, userCacheKey(userID), user, userCacheTTL); err != nil {
			logger.WarnF(ctx, "[OAuthCache] Redis write failed for user %d: %v", userID, err)
		}
	}
}

// InvalidateCachedUser removes the cached account from each process.
func InvalidateCachedUser(ctx context.Context, userID uint64) {
	ensureUserCacheListener(ctx)
	userRAM.Invalidate(userID)
	if db.Redis != nil {
		if err := db.Redis.Del(ctx, db.PrefixedKey(userCacheKey(userID))).Err(); err != nil {
			logger.WarnF(ctx, "[OAuthCache] Redis delete failed for user %d: %v", userID, err)
		}
		channel := db.PrefixedKey(oauthUserInvalidationChannel)
		if err := db.Redis.Publish(ctx, channel, strconv.FormatUint(userID, 10)).Err(); err != nil {
			logger.WarnF(ctx, "[OAuthCache] Pub/Sub invalidation failed for user %d: %v", userID, err)
		}
	}
}

// StopOauthCacheListener stops the account cache subscription.
func StopOauthCacheListener() {
	userCacheListenerMu.Lock()
	defer userCacheListenerMu.Unlock()
	if userCachePubSub != nil {
		// The listener exits after the subscription is closed.
		_ = userCachePubSub.Close()
		<-userCacheDone
		userCachePubSub, userCacheDone = nil, nil
	}
}

// ResetOauthRAMCacheForTest clears only the process-local RAM cache.
func ResetOauthRAMCacheForTest() {
	userRAM.InvalidateAll()
}
