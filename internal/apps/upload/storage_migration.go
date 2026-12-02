// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package upload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

const (
	// StorageMigrationTask is the Asynq task name for storage migration.
	StorageMigrationTask = "storage:migrate"
	// TaskTypeStorageMigration is the task metadata type for storage migration.
	TaskTypeStorageMigration = "storage_migration"
)

// StorageMigrationMeta describes the manually dispatchable migration task.
var StorageMigrationMeta = task.TaskMeta{
	Type:         TaskTypeStorageMigration,
	AsynqTask:    StorageMigrationTask,
	Name:         "Migrate file storage",
	Description:  "Migrate files from active storage to the target backend; files remain read-only during migration",
	SupportsTime: false,
	MaxRetry:     task.DefaultMaxRetry,
	Queue:        task.QueueDefault,
	Retryable:    true,
	Params: []task.TaskParam{
		{
			Name:        "target",
			Label:       "Target storage configuration (JSON)",
			Type:        "text",
			Required:    true,
			Placeholder: `{"driver": "s3", "local": {"root": "."}, "s3": {"bucket": "my-bucket", ...}}`,
			Description: "Complete JSON configuration of the target storage backend",
		},
	},
}

// MigrationHandler copies stored objects and activates the target backend.
type MigrationHandler struct{}

var (
	_ task.TaskHandler      = (*MigrationHandler)(nil)
	_ task.PayloadValidator = (*MigrationHandler)(nil)
)

// ValidatePayload rejects duplicate active migrations through the task framework.
func (h *MigrationHandler) ValidatePayload(payload []byte) ([]byte, error) {
	normalized, _, err := normalizeMigrationPayload(context.Background(), payload)
	if err != nil {
		return payload, err
	}
	active, err := hasUnresolvedMigrationTask(context.Background())
	if err != nil {
		return payload, err
	}
	if active {
		return payload, errors.New("storage migration task is already unresolved")
	}
	return normalized, nil
}

// Execute migrates all unique active-storage objects to the pending backend.
func (h *MigrationHandler) Execute(ctx context.Context, payload []byte) (*task.TaskResult, error) {
	releaseLock, err := acquireMigrationLock(ctx)
	if err != nil {
		return nil, err
	}
	defer releaseLock()

	active, err := objectstore.LoadConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load active storage config: %w", err)
	}
	target, err := parseMigrationTargetConfig(ctx, payload)
	if err != nil {
		return nil, err
	}
	if target.Driver == active.Driver {
		if err := objectstore.SaveActiveConfig(ctx, target); err != nil {
			return nil, fmt.Errorf("activate same-driver storage config: %w", err)
		}
		message := fmt.Sprintf("Storage configuration updated; active storage remains %s", target.Driver)
		task.AppendLog(ctx, "%s", message)
		return &task.TaskResult{Message: message}, nil
	}

	total, err := repository.CountDistinctActiveFilePaths(ctx)
	if err != nil {
		return nil, fmt.Errorf("count source objects: %w", err)
	}
	if total == 0 {
		if err := objectstore.SaveActiveConfig(ctx, target); err != nil {
			return nil, fmt.Errorf("activate empty storage config: %w", err)
		}
		message := fmt.Sprintf("Current storage has no objects to migrate; active storage switched to %s", target.Driver)
		task.AppendLog(ctx, "%s", message)
		return &task.TaskResult{Message: message}, nil
	}

	sourceBackend, err := objectstore.NewBackend(ctx, active, active.Driver)
	if err != nil {
		return nil, fmt.Errorf("create source storage: %w", err)
	}
	targetBackend, err := objectstore.NewBackend(ctx, target, target.Driver)
	if err != nil {
		return nil, fmt.Errorf("create target storage: %w", err)
	}

	task.AppendLog(ctx, "Starting storage migration: %s -> %s, total objects: %d", active.Driver, target.Driver, total)
	migrated, err := migrateObjects(ctx, sourceBackend, targetBackend, total)
	if err != nil {
		return nil, err
	}

	if err := objectstore.SaveActiveConfig(ctx, target); err != nil {
		return nil, fmt.Errorf("activate target storage: %w", err)
	}
	message := fmt.Sprintf("Storage migration completed; migrated %d objects, active storage switched to %s", migrated, target.Driver)
	task.AppendLog(ctx, "%s", message)
	return &task.TaskResult{Message: message}, nil
}

func acquireMigrationLock(ctx context.Context) (func(), error) {
	if db.Redis == nil {
		return func() {}, nil
	}
	const (
		cleanupTimeout  = 5 * time.Second
		renewalInterval = 10 * time.Minute
	)

	lockKey := db.PrefixedKey("lock:storage:migrate")
	ok, err := db.Redis.SetNX(ctx, lockKey, "locked", time.Hour).Result()
	if err != nil {
		return nil, fmt.Errorf("acquire migration lock: %w", err)
	}
	if !ok {
		return nil, errors.New("another storage migration task is already running")
	}

	stopRenewal := make(chan struct{})
	//nolint:contextcheck,gosec
	util.Go(func() {
		ticker := time.NewTicker(renewalInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				renewCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
				if err := db.Redis.Expire(renewCtx, lockKey, time.Hour).Err(); err != nil {
					logger.WarnF(renewCtx, "Failed to renew storage migration lock: %v", err)
				}
				cancel()
			case <-stopRenewal:
				return
			case <-ctx.Done():
				return
			}
		}
	})

	//nolint:contextcheck
	return func() {
		close(stopRenewal)
		cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if err := db.Redis.Del(cleanupCtx, lockKey).Err(); err != nil {
			logger.WarnF(cleanupCtx, "Failed to release storage migration lock: %v", err)
		}
	}, nil
}

func latestMigrationExecution(ctx context.Context) (*model.TaskExecution, bool, error) {
	return repository.GetLatestTaskExecutionByTaskType(ctx, StorageMigrationTask)
}

func parseMigrationTargetConfig(ctx context.Context, payload []byte) (objectstore.Config, error) {
	if strings.TrimSpace(string(payload)) == "" {
		return objectstore.Config{}, errors.New("storage migration target payload is required")
	}

	var raw struct {
		Target json.RawMessage `json:"target"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return objectstore.Config{}, fmt.Errorf("parse storage migration payload envelope: %w", err)
	}
	if len(raw.Target) == 0 {
		return objectstore.Config{}, errors.New("storage migration target payload is required")
	}

	targetBytes := raw.Target
	var targetStr string
	if err := json.Unmarshal(raw.Target, &targetStr); err == nil {
		targetBytes = []byte(targetStr)
	}

	var target objectstore.Config
	if err := json.Unmarshal(targetBytes, &target); err != nil {
		return objectstore.Config{}, fmt.Errorf("parse target storage config: %w", err)
	}

	current, err := objectstore.LoadConfig(ctx)
	if err != nil {
		return objectstore.Config{}, fmt.Errorf("load active storage config: %w", err)
	}
	target = objectstore.MergeMaskedSecrets(target, current)
	if err := objectstore.ValidateConfig(target); err != nil {
		return objectstore.Config{}, fmt.Errorf("validate target storage config: %w", err)
	}
	return target, nil
}

func normalizeMigrationPayload(ctx context.Context, payload []byte) ([]byte, objectstore.Config, error) {
	target, err := parseMigrationTargetConfig(ctx, payload)
	if err != nil {
		return nil, objectstore.Config{}, err
	}
	type storageMigrationPayload struct {
		Target objectstore.Config `json:"target"`
	}
	normalized, err := json.Marshal(storageMigrationPayload{Target: target})
	if err != nil {
		return nil, objectstore.Config{}, fmt.Errorf("marshal storage migration payload: %w", err)
	}
	return normalized, target, nil
}

func hasUnresolvedMigrationTask(ctx context.Context) (bool, error) {
	execution, ok, err := latestMigrationExecution(ctx)
	if err != nil || !ok {
		return false, err
	}
	return execution.Status == model.TaskExecutionStatusPending || execution.Status == model.TaskExecutionStatusRunning, nil
}

func migrateObjects(
	ctx context.Context,
	sourceBackend objectstore.Backend,
	targetBackend objectstore.Backend,
	total int64,
) (int64, error) {
	const batchSize = 50
	const migrationConcurrency = 10
	const sha256HexLength = 64
	var migrated atomic.Int64
	var lastFilePath string
	for {
		if err := ctx.Err(); err != nil {
			return migrated.Load(), fmt.Errorf("storage migration canceled: %w", err)
		}

		task.AppendLog(ctx, "Querying next migration batch; migrated: %d/%d", migrated.Load(), total)

		objects, err := repository.ListDistinctActiveStorageObjects(ctx, lastFilePath, batchSize)
		if err != nil {
			return migrated.Load(), fmt.Errorf("query source objects: %w", err)
		}
		if len(objects) == 0 {
			task.AppendLog(ctx, "All objects have been migrated")
			break
		}

		lastFilePath = objects[len(objects)-1].FilePath
		task.AppendLog(ctx, "Fetched migration batch; requested size: %d, actual objects: %d", batchSize, len(objects))

		var g errgroup.Group
		g.SetLimit(migrationConcurrency)

		for _, object := range objects {
			obj := object
			g.Go(func() error {
				if err := migrateSingleObject(ctx, sourceBackend, targetBackend, obj, sha256HexLength); err != nil {
					return err
				}
				migrated.Add(1)
				return nil
			})
		}

		if err := g.Wait(); err != nil {
			return migrated.Load(), err
		}

		task.AppendLog(ctx, "Current migration batch completed. Progress: %d/%d", migrated.Load(), total)
	}
	return migrated.Load(), nil
}

func migrateSingleObject(
	ctx context.Context,
	sourceBackend objectstore.Backend,
	targetBackend objectstore.Backend,
	obj repository.UploadStorageObject,
	sha256HexLength int,
) error {
	if shouldSkipMigration(ctx, targetBackend, obj) {
		task.AppendLog(ctx, "[Migration skipped] Identical file already exists in target storage: %s", obj.FilePath)
		return nil
	}

	task.AppendLog(ctx, "[Migration started] Reading file from source storage: %s", obj.FilePath)
	source, err := sourceBackend.Get(ctx, obj.FilePath)
	if err != nil {
		if isNotFoundError(err) {
			return markMissingMigrationObjectDeleted(ctx, obj.FilePath, err)
		}
		return fmt.Errorf("open source object %q: %w", obj.FilePath, err)
	}
	task.AppendLog(ctx, "[Transfer] Uploading file to target storage: %s (size: %d bytes, type: %s)", obj.FilePath, obj.FileSize, obj.MimeType)
	targetResult, putErr := targetBackend.Put(ctx, obj.FilePath, source.Body, obj.FileSize, obj.MimeType)
	closeErr := source.Body.Close()
	if putErr != nil {
		return fmt.Errorf("copy object %q: %w", obj.FilePath, putErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close source object %q: %w", obj.FilePath, closeErr)
	}

	if len(obj.Hash) == sha256HexLength {
		if err := verifyMigratedObjectHash(ctx, targetBackend, targetResult.Key, obj); err != nil {
			return err
		}
	}

	if targetResult.Key != obj.FilePath {
		task.AppendLog(ctx, "[Database update] Updating file path: %s -> %s", obj.FilePath, targetResult.Key)
		updatedIDs, err := repository.UpdateActiveUploadsFilePath(ctx, obj.FilePath, targetResult.Key)
		if err != nil {
			return fmt.Errorf("update migrated object %q: %w", obj.FilePath, err)
		}
		for _, id := range updatedIDs {
			InvalidateUploadMetaCache(ctx, id)
		}
	}
	task.AppendLog(ctx, "[Migration succeeded] File migration completed: %s", targetResult.Key)
	return nil
}

func verifyMigratedObjectHash(
	ctx context.Context,
	targetBackend objectstore.Backend,
	targetKey string,
	obj repository.UploadStorageObject,
) error {
	task.AppendLog(ctx, "[Verification] Checking target file consistency (SHA-256): %s", targetKey)
	targetObj, err := targetBackend.Get(ctx, targetKey)
	if err != nil {
		return fmt.Errorf("retrieve target object for verification %q: %w", obj.FilePath, err)
	}
	if targetObj == nil || targetObj.Body == nil {
		return fmt.Errorf("retrieve target object for verification %q: object or body is nil", obj.FilePath)
	}
	defer func() { _ = targetObj.Body.Close() }()

	h := sha256.New()
	if _, copyErr := io.Copy(h, targetObj.Body); copyErr != nil {
		return fmt.Errorf("read target object for verification %q: %w", obj.FilePath, copyErr)
	}
	computedHash := hex.EncodeToString(h.Sum(nil))
	if computedHash != obj.Hash {
		return fmt.Errorf("integrity check failed for %q: got hash %s, want %s", obj.FilePath, computedHash, obj.Hash)
	}
	task.AppendLog(ctx, "[Verified] File consistency check succeeded: %s", targetKey)
	return nil
}

func shouldSkipMigration(
	ctx context.Context,
	targetBackend objectstore.Backend,
	obj repository.UploadStorageObject,
) bool {
	targetObj, err := targetBackend.Get(ctx, obj.FilePath)
	if err != nil || targetObj == nil || targetObj.Body == nil {
		return false
	}
	defer func() {
		_ = targetObj.Body.Close()
	}()

	return targetObj.ContentLength == obj.FileSize
}

func markMissingMigrationObjectDeleted(
	ctx context.Context,
	filePath string,
	sourceErr error,
) error {
	task.AppendLog(ctx, "Warning: source file is missing; marking it deleted and skipping: %s (error: %v)", filePath, sourceErr)

	var affectedIDs []uint64
	err := repository.RunInTransaction(ctx, func(tx *gorm.DB) error {
		uploads, listErr := repository.ListActiveUploadsByFilePathForUpdateTx(tx, filePath)
		if listErr != nil {
			return listErr
		}
		for i := range uploads {
			transitioned, removeErr := RemoveLockedTx(tx, &uploads[i])
			if removeErr != nil {
				return removeErr
			}
			if transitioned {
				affectedIDs = append(affectedIDs, uploads[i].ID)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("mark missing object deleted %q: %w", filePath, err)
	}
	for _, id := range affectedIDs {
		InvalidateUploadMetaCache(ctx, id)
	}
	return nil
}

func isNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	errStr := strings.ToLower(err.Error())
	for _, sub := range []string{"not found", "nosuchkey", "nosuchbucket", "404", "does not exist"} {
		if strings.Contains(errStr, sub) {
			return true
		}
	}
	return false
}
