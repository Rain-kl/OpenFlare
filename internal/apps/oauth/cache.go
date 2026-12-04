// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package oauth

import (
	"context"
	"errors"
	"fmt"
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
	tokenCacheTTL = 5 * time.Minute
	userCacheTTL  = 5 * time.Minute

	//nolint:gosec // This is a Redis Pub/Sub channel name, not a credential
	oauthTokenInvalidationChannel = "oauth:token_invalidation"
	oauthUserInvalidationChannel  = "oauth:user_invalidation"
)

var errCacheMiss = errors.New("cache miss")

type oauthCache[K comparable, V any] struct {
	ram          *ram.Cache[K, *V]
	ttl          time.Duration
	channel      string
	keyPrefix    string
	keyFunc      func(K) string
	formatMsg    func(K) string
	parseMsg     func(string) (K, bool)
	listenerMu   sync.Mutex
	listenerOnce sync.Once
	cancel       context.CancelFunc
	done         chan struct{}
}

func newOAuthCache[K comparable, V any](
	ramCache *ram.Cache[K, *V],
	ttl time.Duration,
	channel string,
	keyPrefix string,
	keyFunc func(K) string,
	formatMsg func(K) string,
	parseMsg func(string) (K, bool),
) *oauthCache[K, V] {
	return &oauthCache[K, V]{
		ram:       ramCache,
		ttl:       ttl,
		channel:   channel,
		keyPrefix: keyPrefix,
		keyFunc:   keyFunc,
		formatMsg: formatMsg,
		parseMsg:  parseMsg,
	}
}

func (c *oauthCache[K, V]) ensureListener() {
	if db.Redis == nil {
		return
	}
	c.listenerOnce.Do(c.startListener)
}

func (c *oauthCache[K, V]) startListener() {
	redisClient := db.Redis
	if redisClient == nil {
		return
	}

	c.listenerMu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.cancel = cancel
	c.done = done
	c.listenerMu.Unlock()

	util.Go(func() {
		defer cancel()
		defer close(done)

		pubsub := redisClient.Subscribe(ctx, c.channel)
		defer func() {
			_ = pubsub.Close()
		}()

		util.Go(func() {
			<-ctx.Done()
			_ = pubsub.Close()
		})

		for msg := range pubsub.Channel() {
			payload := msg.Payload
			if payload == "" || payload == "*" || payload == "reset" {
				c.ram.InvalidateAll()
				continue
			}
			if key, ok := c.parseMsg(payload); ok {
				c.ram.Invalidate(key)
			}
		}
	})
}

func (c *oauthCache[K, V]) stopListener() {
	c.listenerMu.Lock()
	cancel := c.cancel
	done := c.done
	c.cancel = nil
	c.done = nil
	c.listenerOnce = sync.Once{}
	c.listenerMu.Unlock()

	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}

func (c *oauthCache[K, V]) get(ctx context.Context, key K) (*V, error) {
	c.ensureListener()

	if val, ok := c.ram.GetIfPresent(key); ok {
		return val, nil
	}

	if db.Redis != nil {
		var val V
		redisKey := c.keyPrefix + c.keyFunc(key)
		if err := db.GetJSON(ctx, redisKey, &val); err == nil {
			c.ram.Set(key, &val)
			return &val, nil
		} else if !errors.Is(err, redis.Nil) {
			logger.WarnF(ctx, "[OAuthCache] Redis read failed for %s: %v", redisKey, err)
		}
	}
	return nil, errCacheMiss
}

func (c *oauthCache[K, V]) set(ctx context.Context, key K, val *V) {
	c.ensureListener()

	c.ram.Set(key, val)
	if db.Redis != nil {
		redisKey := c.keyPrefix + c.keyFunc(key)
		if err := db.SetJSON(ctx, redisKey, val, c.ttl); err != nil {
			logger.WarnF(ctx, "[OAuthCache] Redis write failed for %s: %v", redisKey, err)
		}
	}
}

func (c *oauthCache[K, V]) invalidate(ctx context.Context, key K) {
	c.ensureListener()

	c.ram.Invalidate(key)
	if db.Redis != nil {
		redisKey := c.keyPrefix + c.keyFunc(key)
		if err := db.Redis.Del(ctx, db.PrefixedKey(redisKey)).Err(); err != nil {
			logger.WarnF(ctx, "[OAuthCache] Redis delete failed for %s: %v", redisKey, err)
		}
		if err := db.Redis.Publish(ctx, c.channel, c.formatMsg(key)).Err(); err != nil {
			logger.WarnF(ctx, "[OAuthCache] Pub/Sub invalidation failed on %s: %v", c.channel, err)
		}
	}
}

var (
	tokenRAM = ram.MustNew[string, *identity.AccessToken](ram.Options{MaximumSize: 2048})
	userRAM  = ram.MustNew[uint64, *identity.User](ram.Options{MaximumSize: 2048})

	tokenCache = newOAuthCache(
		tokenRAM,
		tokenCacheTTL,
		oauthTokenInvalidationChannel,
		"oauth:token:",
		func(tokenHash string) string { return tokenHash },
		func(tokenHash string) string { return tokenHash },
		func(payload string) (string, bool) { return payload, payload != "" },
	)

	userCache = newOAuthCache(
		userRAM,
		userCacheTTL,
		oauthUserInvalidationChannel,
		"oauth:user:",
		func(userID uint64) string { return fmt.Sprintf("%d", userID) },
		func(userID uint64) string { return strconv.FormatUint(userID, 10) },
		func(payload string) (uint64, bool) {
			id, err := strconv.ParseUint(payload, 10, 64)
			return id, err == nil
		},
	)
)

// GetCachedToken 获取缓存的 AccessToken
func GetCachedToken(ctx context.Context, tokenHash string) (*identity.AccessToken, error) {
	return tokenCache.get(ctx, tokenHash)
}

// SetCachedToken 设置 AccessToken 缓存
func SetCachedToken(ctx context.Context, tokenHash string, token *identity.AccessToken) {
	tokenCache.set(ctx, tokenHash, token)
}

// InvalidateCachedToken 吊销/删除 token 缓存
func InvalidateCachedToken(ctx context.Context, tokenHash string) {
	tokenCache.invalidate(ctx, tokenHash)
}

// GetCachedUser 获取缓存的 User
func GetCachedUser(ctx context.Context, userID uint64) (*identity.User, error) {
	return userCache.get(ctx, userID)
}

// SetCachedUser 设置 User 缓存
func SetCachedUser(ctx context.Context, userID uint64, u *identity.User) {
	userCache.set(ctx, userID, u)
}

// InvalidateCachedUser 吊销/失效 User 缓存
func InvalidateCachedUser(ctx context.Context, userID uint64) {
	userCache.invalidate(ctx, userID)
}

// StopOauthCacheListener stops both token and user Redis Pub/Sub subscription listeners and resets the sync.Once guards.
func StopOauthCacheListener() {
	tokenCache.stopListener()
	userCache.stopListener()
}

// ResetOauthRAMCacheForTest clears only the process-local RAM cache.
func ResetOauthRAMCacheForTest() {
	tokenRAM.InvalidateAll()
	userRAM.InvalidateAll()
}
