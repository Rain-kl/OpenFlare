// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/pkg/util"
	"github.com/redis/go-redis/v9"
)

// PubSubListener manages a lazy-started Redis Pub/Sub invalidation loop with
// synchronized Start/Stop lifecycle so caches can attach safely in tests and
// shut down cleanly on process exit.
type PubSubListener struct {
	mu            sync.Mutex
	started       bool
	cancel        context.CancelFunc
	done          chan struct{}
	channels      []string
	waitSubscribe time.Duration
	onMessage     func(ctx context.Context, msg *redis.Message)
}

// NewPubSubListener builds a Pub/Sub invalidation listener for the unprefixed channel names.
func NewPubSubListener(
	channels []string,
	waitSubscribe time.Duration,
	onMessage func(ctx context.Context, msg *redis.Message),
) *PubSubListener {
	copied := append([]string(nil), channels...)
	return &PubSubListener{
		channels:      copied,
		waitSubscribe: waitSubscribe,
		onMessage:     onMessage,
	}
}

// Ensure attaches the subscription once when db.Redis is non-nil.
func (l *PubSubListener) Ensure(ctx context.Context) {
	if l == nil || ctx == nil || Redis == nil || len(l.channels) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started || Redis == nil {
		return
	}

	redisClient := Redis
	prefixed := make([]string, len(l.channels))
	for i, ch := range l.channels {
		prefixed[i] = PrefixedKey(ch)
	}

	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	pubsub := redisClient.Subscribe(loopCtx, prefixed...)
	if l.waitSubscribe > 0 {
		subCtx, subCancel := context.WithTimeout(ctx, l.waitSubscribe)
		_, subErr := pubsub.Receive(subCtx)
		subCancel()
		if subErr != nil {
			log.Printf("[PubSub] subscribe %v failed: %v\n", prefixed, subErr)
			cancel()
			_ = pubsub.Close()
			return
		}
	}

	done := make(chan struct{})
	l.cancel = cancel
	l.done = done
	l.started = true

	util.Go(func() {
		defer close(done)
		defer func() { _ = pubsub.Close() }()

		util.Go(func() {
			<-loopCtx.Done()
			_ = pubsub.Close()
		})

		for msg := range pubsub.Channel() {
			if l.onMessage != nil {
				l.onMessage(loopCtx, msg)
			}
		}
	})
}

// Stop cancels the active subscription loop, waits for exit, and resets state for re-attach.
func (l *PubSubListener) Stop() {
	if l == nil {
		return
	}
	l.mu.Lock()
	cancel := l.cancel
	done := l.done
	l.cancel = nil
	l.done = nil
	l.started = false
	l.mu.Unlock()

	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}

// PublishInvalidation publishes an invalidation payload on the prefixed Redis channel when Redis is active.
func PublishInvalidation(ctx context.Context, channel string, payload any) error {
	if Redis == nil {
		return nil
	}
	return Redis.Publish(ctx, PrefixedKey(channel), payload).Err()
}
