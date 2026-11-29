// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package cap

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/internal/testhelper"
)

func TestCurrentSettingsLoadsSnapshotOnce(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()

	ResetRuntimeSettingsForTest()
	repository.ResetSystemConfigRAMCacheForTest()

	first, err := CurrentSettings(ctx)
	if err != nil {
		t.Fatalf("CurrentSettings() first error = %v", err)
	}
	if first.ChallengeCount != 1 {
		t.Fatalf("CurrentSettings().ChallengeCount = %d, want %d", first.ChallengeCount, 1)
	}

	if err := db.DB(ctx).Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeyCapChallengeCount).
		Update("value", "4").Error; err != nil {
		t.Fatalf("Update(cap_challenge_count) error = %v", err)
	}
	if err := repository.InvalidateSystemConfigCache(ctx, model.ConfigKeyCapChallengeCount); err != nil {
		t.Fatalf("InvalidateSystemConfigCache() error = %v", err)
	}
	InvalidateRuntimeSettings()

	second, err := CurrentSettings(ctx)
	if err != nil {
		t.Fatalf("CurrentSettings() second error = %v", err)
	}
	if second.ChallengeCount != 4 {
		t.Fatalf("CurrentSettings().ChallengeCount = %d, want %d", second.ChallengeCount, 4)
	}
}

func TestProtectionEnabledReflectsLoginSwitch(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()

	ResetRuntimeSettingsForTest()

	if ProtectionEnabled(ctx) {
		t.Fatal("ProtectionEnabled() = true, want false from seed defaults")
	}

	if err := db.DB(ctx).Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeyCapLoginEnabled).
		Update("value", "true").Error; err != nil {
		t.Fatalf("Update(cap_login_enabled) error = %v", err)
	}
	if err := repository.InvalidateSystemConfigCache(ctx, model.ConfigKeyCapLoginEnabled); err != nil {
		t.Fatalf("InvalidateSystemConfigCache() error = %v", err)
	}
	InvalidateRuntimeSettings()

	if !ProtectionEnabled(ctx) {
		t.Fatal("ProtectionEnabled() = false, want true after config update")
	}
}

func TestParseRuntimeSettingsUsesDefaultsForMissingKeys(t *testing.T) {
	settings := parseRuntimeSettings(map[string]model.SystemConfig{})

	if settings.ChallengeCount != defaultChallengeCount {
		t.Fatalf("ChallengeCount = %d, want %d", settings.ChallengeCount, defaultChallengeCount)
	}
	if settings.ChallengeTTL != defaultChallengeTTL {
		t.Fatalf("ChallengeTTL = %s, want %s", settings.ChallengeTTL, defaultChallengeTTL)
	}
	if settings.TokenTTL != defaultTokenTTL {
		t.Fatalf("TokenTTL = %s, want %s", settings.TokenTTL, defaultTokenTTL)
	}
}

func TestRuntimeSettings_LazyRedisAndPubSubInvalidation(t *testing.T) {
	sqliteDB, mr, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()

	// Ensure reading settings when db.Redis is temporarily nil does not burn listenerOnce.
	savedRedis := db.Redis
	db.Redis = nil
	ResetRuntimeSettingsForTest()

	if err := sqliteDB.Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeyCapChallengeCount).
		Update("value", "2").Error; err != nil {
		t.Fatalf("Update(cap_challenge_count) error = %v", err)
	}
	if err := repository.InvalidateSystemConfigCache(ctx, model.ConfigKeyCapChallengeCount); err != nil {
		t.Fatalf("InvalidateSystemConfigCache() error = %v", err)
	}

	first, err := CurrentSettings(ctx)
	if err != nil {
		t.Fatalf("CurrentSettings() without Redis error = %v", err)
	}
	if first.ChallengeCount != 2 {
		t.Fatalf("CurrentSettings().ChallengeCount = %d, want 2", first.ChallengeCount)
	}

	// Restore Redis and trigger another read so the Pub/Sub listener attaches.
	db.Redis = savedRedis
	if _, err := CurrentSettings(ctx); err != nil {
		t.Fatalf("CurrentSettings() with Redis error = %v", err)
	}

	if err := sqliteDB.Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeyCapChallengeCount).
		Update("value", "6").Error; err != nil {
		t.Fatalf("Update(cap_challenge_count) error = %v", err)
	}
	if err := repository.InvalidateSystemConfigCache(ctx, model.ConfigKeyCapChallengeCount); err != nil {
		t.Fatalf("InvalidateSystemConfigCache() error = %v", err)
	}

	payload, _ := json.Marshal(struct {
		Key string `json:"key"`
	}{Key: model.ConfigKeyCapChallengeCount})
	if err := savedRedis.Publish(ctx, repository.SystemConfigInvalidationChannel, string(payload)).Err(); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if settingsStore.snapshot.Load() == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	updated, err := CurrentSettings(ctx)
	if err != nil {
		t.Fatalf("CurrentSettings() after invalidation error = %v", err)
	}
	if updated.ChallengeCount != 6 {
		t.Fatalf("CurrentSettings().ChallengeCount = %d, want 6", updated.ChallengeCount)
	}
	_ = mr
}

func TestInstallTestRuntimeSettings(t *testing.T) {
	cleanup := InstallTestRuntimeSettings(RuntimeSettings{
		LoginEnabled:   true,
		ChallengeCount: 2,
		TokenTTL:       30 * time.Minute,
	})
	defer cleanup()

	settings, err := CurrentSettings(context.Background())
	if err != nil {
		t.Fatalf("CurrentSettings() error = %v", err)
	}
	if !settings.LoginEnabled {
		t.Fatal("LoginEnabled = false, want true")
	}
	if settings.ChallengeCount != 2 {
		t.Fatalf("ChallengeCount = %d, want %d", settings.ChallengeCount, 2)
	}
}
