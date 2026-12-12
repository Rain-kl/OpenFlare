// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
	"github.com/stretchr/testify/require"
)

func TestAccessBatchTracingExcludesScriptArguments(t *testing.T) {
	ctx := t.Context()
	for _, command := range []string{"eval", "evalsha"} {
		require.True(t, omitStreamStatement(redis.NewCmd(ctx, command, "body", 1, AccessStreamKey(), "payload")))
		require.False(t, omitStreamStatement(redis.NewCmd(ctx, command, "body", 1, "another-key", "data")))
	}
	require.True(t, omitStreamStatement(redis.NewCmd(ctx, "auth", "secret")))
}

func TestRedisMaintNotificationsConfig(t *testing.T) {
	for _, test := range []struct {
		name    string
		enabled bool
		want    maintnotifications.Mode
	}{
		{name: "disabled by default", enabled: false, want: maintnotifications.ModeDisabled},
		{name: "auto when enabled", enabled: true, want: maintnotifications.ModeAuto},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := redisMaintNotificationsConfig(test.enabled)
			if cfg.Mode != test.want {
				t.Fatalf("maintenance notifications mode = %v, want %v", cfg.Mode, test.want)
			}
		})
	}
}

func TestRedisJSONAndHashHelpers(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	prevRedis := Redis
	prevPrefix := config.Config.Redis.KeyPrefix
	Redis = client
	config.Config.Redis.KeyPrefix = "test:"
	t.Cleanup(func() {
		Redis = prevRedis
		config.Config.Redis.KeyPrefix = prevPrefix
	})

	require.Equal(t, "test:session:1", PrefixedKey("session:1"))

	type sample struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	ctx := context.Background()

	require.NoError(t, SetJSON(ctx, "item", sample{Name: "alpha", Count: 3}, time.Minute))
	var got sample
	require.NoError(t, GetJSON(ctx, "item", &got))
	require.Equal(t, sample{Name: "alpha", Count: 3}, got)

	require.NoError(t, HSetJSON(ctx, "cfg", "k1", sample{Name: "beta", Count: 7}))
	var gotField sample
	require.NoError(t, HGetJSON(ctx, "cfg", "k1", &gotField))
	require.Equal(t, sample{Name: "beta", Count: 7}, gotField)

	require.NoError(t, HDel(ctx, "cfg", "k1"))
	require.ErrorIs(t, HGetJSON(ctx, "cfg", "k1", &gotField), redis.Nil)
}
