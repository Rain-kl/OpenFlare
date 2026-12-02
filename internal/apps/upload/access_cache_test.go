// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package upload

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
)

func TestLoadMigrationAccessStateTracksActiveMigrationAndInvalidation(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ResetAccessCaches()

	ctx := context.Background()
	initial := loadMigrationAccessState(ctx)
	if initial.ReadOnly || initial.HasTarget {
		t.Fatalf("expected non-readonly state without migration tasks, got %+v", initial)
	}

	targetCfg := objectstore.DefaultConfig()
	payload, err := json.Marshal(struct {
		Target objectstore.Config `json:"target"`
	}{Target: targetCfg})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := dbConn.Create(&model.TaskExecution{
		TaskID:      "mig-1",
		TaskType:    StorageMigrationTask,
		TaskName:    "Migrate",
		Status:      model.TaskExecutionStatusRunning,
		Payload:     string(payload),
		TriggeredBy: "admin",
	}).Error; err != nil {
		t.Fatalf("seed migration execution: %v", err)
	}

	// Still cached until reset.
	if cached := loadMigrationAccessState(ctx); cached.ReadOnly {
		t.Fatalf("expected cached non-readonly state before reset, got %+v", cached)
	}

	ResetAccessCaches()
	active := loadMigrationAccessState(ctx)
	if !active.ReadOnly || !active.HasTarget {
		t.Fatalf("expected readonly=true and hasTarget=true after reset, got %+v", active)
	}
}

func TestIsFilePublicUsesCachedWhitelist(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ResetAccessCaches()

	ctx := context.Background()
	if !isFilePublic(ctx, "avatar") {
		t.Fatal("expected avatar to be public by default")
	}
	if isFilePublic(ctx, "attachment") {
		t.Fatal("expected attachment to be private by default")
	}
	if !isFilePublic(ctx, "AVATAR") {
		t.Fatal("expected whitelist lookup to be case-insensitive")
	}
}

func TestResetAccessCachesRefreshesWhitelist(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ResetAccessCaches()

	ctx := context.Background()
	if !isFilePublic(ctx, "avatar") {
		t.Fatal("expected seeded avatar whitelist before reset")
	}

	var sc model.SystemConfig
	if err := dbConn.Where("key = ?", model.ConfigKeyFileAccessWhitelist).First(&sc).Error; err != nil {
		t.Fatalf("load whitelist config: %v", err)
	}
	sc.Value = `["attachment"]`
	if err := dbConn.Save(&sc).Error; err != nil {
		t.Fatalf("save whitelist config: %v", err)
	}
	if err := db.HSetJSON(ctx, repository.SystemConfigRedisHashKey, model.ConfigKeyFileAccessWhitelist, &sc); err != nil {
		t.Fatalf("refresh whitelist redis cache: %v", err)
	}
	repository.ResetSystemConfigRAMCacheForTest()

	ResetAccessCaches()
	if !isFilePublic(ctx, "attachment") {
		t.Fatal("expected attachment to be public after whitelist refresh")
	}
	if isFilePublic(ctx, "avatar") {
		t.Fatal("expected avatar to be private after whitelist refresh")
	}
}

func TestAccessCacheTTLExpires(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ResetAccessCaches()

	ctx := context.Background()
	_ = loadFileAccessWhitelist(ctx)

	fileAccessWhitelistCache.mu.Lock()
	fileAccessWhitelistCache.checkedAt = time.Now().Add(-accessCacheTTL - time.Second)
	fileAccessWhitelistCache.mu.Unlock()

	// Should still work after TTL by reloading from config.
	if !isFilePublic(ctx, "avatar") {
		t.Fatal("expected whitelist reload after TTL expiration")
	}
}

func TestAccessCacheLazyRedisAttachmentAndPubSubInvalidation(t *testing.T) {
	StopAccessCacheListener()
	defer StopAccessCacheListener()

	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ResetAccessCaches()

	ctx := context.Background()
	savedRedis := db.Redis
	db.Redis = nil

	// Calling before Redis is attached must not consume accessListenerOnce.
	if !isFilePublic(ctx, "avatar") {
		t.Fatal("expected avatar to be public without Redis")
	}

	db.Redis = savedRedis
	// Now attach listener by loading again.
	_ = loadFileAccessWhitelist(ctx)
	time.Sleep(50 * time.Millisecond)

	var sc model.SystemConfig
	if err := dbConn.Where("key = ?", model.ConfigKeyFileAccessWhitelist).First(&sc).Error; err != nil {
		t.Fatalf("load whitelist config: %v", err)
	}
	sc.Value = `["doc"]`
	if err := dbConn.Save(&sc).Error; err != nil {
		t.Fatalf("save whitelist config: %v", err)
	}
	if err := db.HSetJSON(ctx, repository.SystemConfigRedisHashKey, model.ConfigKeyFileAccessWhitelist, &sc); err != nil {
		t.Fatalf("refresh whitelist redis cache: %v", err)
	}
	repository.ResetSystemConfigRAMCacheForTest()

	// Publish invalidation via Redis and poll for local cache eviction.
	PublishAccessCacheInvalidation(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if isFilePublic(ctx, "doc") && !isFilePublic(ctx, "avatar") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("expected pub/sub invalidation to evict file access whitelist after lazy Redis attach")
}
