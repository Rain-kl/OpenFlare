// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
)

func waitForSystemConfigValue(t *testing.T, ctx context.Context, key, want string) model.SystemConfig {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		got, err := settings.GetSystemConfigByKey(ctx, key)
		if err == nil && got.Value == want {
			return got
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for %s == %q (last=%+v err=%v)", key, want, got, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSystemConfigRAMCacheServesUntilInvalidated(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()

	settings.ResetSystemConfigRAMCacheForTest()
	if err := settings.InvalidateAllSystemConfigCaches(ctx); err != nil {
		t.Fatalf("InvalidateAllSystemConfigCaches() error = %v", err)
	}

	warm, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeySiteName)
	if err != nil {
		t.Fatalf("GetSystemConfigByKey(site_name) warm error = %v", err)
	}
	if warm.Value != "OpenFlare" {
		t.Fatalf("GetSystemConfigByKey(site_name).Value = %q, want %q", warm.Value, "OpenFlare")
	}

	if err := dbConn.Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeySiteName).
		Update("value", "ram_probe_value").Error; err != nil {
		t.Fatalf("Update(site_name) error = %v", err)
	}
	if err := db.HDel(ctx, settings.SystemConfigRedisHashKey, model.ConfigKeySiteName); err != nil {
		t.Fatalf("HDel(site_name) error = %v", err)
	}

	cached, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeySiteName)
	if err != nil {
		t.Fatalf("GetSystemConfigByKey(site_name) cached error = %v", err)
	}
	if cached.Value != "OpenFlare" {
		t.Fatalf("GetSystemConfigByKey(site_name).Value = %q, want stale RAM value %q", cached.Value, "OpenFlare")
	}

	if err := settings.InvalidateSystemConfigCache(ctx, model.ConfigKeySiteName); err != nil {
		t.Fatalf("InvalidateSystemConfigCache(site_name) error = %v", err)
	}
	waitForSystemConfigValue(t, ctx, model.ConfigKeySiteName, "ram_probe_value")
}

func TestInvalidateSystemConfigCacheClearsRedisField(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()

	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeySiteName)
	if err != nil {
		t.Fatalf("GetSystemConfigByKey(site_name) error = %v", err)
	}
	_ = sc

	if err := settings.InvalidateSystemConfigCache(ctx, model.ConfigKeySiteName); err != nil {
		t.Fatalf("InvalidateSystemConfigCache(site_name) error = %v", err)
	}

	_, err = db.Redis.HGet(ctx, db.PrefixedKey(settings.SystemConfigRedisHashKey), model.ConfigKeySiteName).Result()
	if !errors.Is(err, redis.Nil) {
		t.Fatalf("HGet(site_name) error = %v, want redis.Nil", err)
	}

	if err := dbConn.Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeySiteName).
		Update("value", "after_invalidate").Error; err != nil {
		t.Fatalf("Update(site_name) error = %v", err)
	}

	waitForSystemConfigValue(t, ctx, model.ConfigKeySiteName, "after_invalidate")
}
