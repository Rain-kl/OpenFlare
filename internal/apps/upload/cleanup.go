// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"
	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"

	"gorm.io/gorm"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	// SystemCleanupTask 系统定期垃圾清理任务标识
	SystemCleanupTask = "system:cleanup"
	// TaskTypeSystemCleanup 系统定期垃圾清理管理类型
	TaskTypeSystemCleanup = "system_cleanup"

	pendingUploadRetentionAge      = time.Hour
	notificationHistoryRetainDays  = -7
	healthEventRetainDays          = -7
	inboxMessageRetainDays         = -90
	inboxCleanupBatchSize          = 500
	pendingUploadCleanupBatchLimit = 100
)

var (
	retiredPackageCleanersMu sync.RWMutex
	retiredPackageCleaners   = make(map[string]func(ctx context.Context, now time.Time) error)
)

// RegisterRetiredPackageCleaner registers or clears a named domain package cleaner run before object deletion.
func RegisterRetiredPackageCleaner(name string, fn func(ctx context.Context, now time.Time) error) {
	retiredPackageCleanersMu.Lock()
	defer retiredPackageCleanersMu.Unlock()
	if fn == nil {
		delete(retiredPackageCleaners, name)
		return
	}
	retiredPackageCleaners[name] = fn
}

func runRetiredPackageCleaners(ctx context.Context, now time.Time) error {
	retiredPackageCleanersMu.RLock()
	names := slices.Sorted(maps.Keys(retiredPackageCleaners))
	cleaners := make([]func(context.Context, time.Time) error, 0, len(names))
	for _, name := range names {
		cleaners = append(cleaners, retiredPackageCleaners[name])
	}
	retiredPackageCleanersMu.RUnlock()

	var errs []error
	for _, cleaner := range cleaners {
		if err := cleaner(ctx, now); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// SystemCleanupMeta represents the task metadata.
var SystemCleanupMeta = task.TaskMeta{
	Type:         TaskTypeSystemCleanup,
	AsynqTask:    SystemCleanupTask,
	Name:         "System cleanup",
	Description:  "Periodically remove unused uploads, historical notifications, resolved health events older than 7 days and expired task execution logs",
	SupportsTime: false,
	MaxRetry:     task.DefaultMaxRetry,
	Queue:        task.QueueDefault,
	Retryable:    true,
}

// SystemCleanupHandler 系统定期垃圾清理异步任务处理器
type SystemCleanupHandler struct{}

var _ task.TaskHandler = (*SystemCleanupHandler)(nil)

// Execute 执行系统清理（包含文件清理、历史推送日志和任务执行日志清理）
func (h *SystemCleanupHandler) Execute(ctx context.Context, _ []byte) (*task.TaskResult, error) {
	if readOnly(ctx) {
		return nil, errors.New(errStorageReadOnly)
	}

	totalProcessed, totalDeleted, err := cleanupPendingUploads(ctx)
	if err != nil {
		return nil, err
	}
	pushHistoryCount := cleanupNotificationHistory(ctx)
	healthEventCount := cleanupHealthEvents(ctx)
	inboxDeletedCount := cleanupInboxMessages(ctx)
	taskLogStats := cleanupLogs(ctx)

	msg := fmt.Sprintf("System cleanup completed. Removed %d/%d unused uploads, %d notification audit records, %d resolved health events, %d inbox messages and %d task execution logs.",
		totalDeleted,
		totalProcessed,
		pushHistoryCount,
		healthEventCount,
		inboxDeletedCount,
		taskLogStats.HighFrequencyDeleted+taskLogStats.LowFrequencyDeleted,
	)
	task.AppendLog(ctx, "%s", msg)
	if err := errors.Join(
		runRetiredPackageCleaners(ctx, time.Now().UTC()),
		cleanupRetiredManagedObjects(ctx),
	); err != nil {
		return nil, err
	}
	return &task.TaskResult{Message: msg}, nil
}

func cleanupRetiredManagedObjects(ctx context.Context) error {
	for {
		items, err := store.ListRetiredManagedUploads(ctx, pendingUploadCleanupBatchLimit)
		if err != nil || len(items) == 0 {
			return err
		}
		_, backend, err := objectstore.Active(ctx)
		if err != nil {
			return err
		}
		for i := range items {
			item := &items[i]
			if err := backend.Delete(ctx, item.FilePath); err != nil {
				return fmt.Errorf("remove retired upload object %d: %w", item.ID, err)
			}
			if err := store.UpdateUpload(ctx, item, map[string]any{"file_path": ""}); err != nil {
				return err
			}
		}
	}
}

func cleanupPendingUploads(ctx context.Context) (totalProcessed, totalDeleted int, err error) {
	var lastID uint64
	cutoff := time.Now().Add(-pendingUploadRetentionAge)

	task.AppendLog(ctx, "Scanning unused uploads, cutoff: %s", cutoff.Format(time.RFC3339))

	for {
		unusedUploads, listErr := store.ListPendingUploadsOlderThan(ctx, lastID, cutoff, pendingUploadCleanupBatchLimit)
		if listErr != nil {
			task.AppendLog(ctx, "Failed to query unused uploads: %v", listErr)
			return totalProcessed, totalDeleted, fmt.Errorf(errQueryUnusedUploadsFailed, listErr)
		}
		if len(unusedUploads) == 0 {
			return totalProcessed, totalDeleted, nil
		}

		task.AppendLog(ctx, "Found %d uploads to clean up in this batch", len(unusedUploads))

		for _, u := range unusedUploads {
			totalProcessed++
			lastID = u.ID

			transitioned := false
			// Multi-step: row lock + ownership-safe soft-delete + stats delta stay orchestrated here.
			if txErr := store.RunInTransaction(ctx, func(tx *gorm.DB) error {
				locked, lockErr := store.GetUploadByIDForUpdateTx(tx, u.ID)
				if lockErr != nil {
					return lockErr
				}
				if locked.Status != model.UploadStatusPending || !locked.CreatedAt.Before(cutoff) {
					return nil
				}
				var removeErr error
				transitioned, removeErr = removeLockedTx(tx, &locked)
				return removeErr
			}); txErr != nil {
				task.AppendLog(ctx, "Failed to clean up upload [ID:%d]: %v", u.ID, txErr)
				continue
			}

			InvalidateUploadMetaCache(ctx, u.ID)
			if transitioned {
				totalDeleted++
			}
		}
	}
}

func cleanupNotificationHistory(ctx context.Context) int64 {
	task.AppendLog(ctx, "Cleaning up notification audit history; retaining the last 7 days...")
	cutoff := time.Now().AddDate(0, 0, notificationHistoryRetainDays)
	pushHistoryCount, err := push.CountPushHistoriesCreatedBefore(ctx, cutoff)
	switch {
	case err != nil:
		task.AppendLog(ctx, "Failed to count notification history for cleanup: %v", err)
	case pushHistoryCount == 0:
		task.AppendLog(ctx, "No notification history requires cleanup (cutoff: %s)", cutoff.Format("2006-01-02 15:04:05"))
	default:
		if _, delErr := push.DeletePushHistoriesCreatedBefore(ctx, cutoff); delErr != nil {
			task.AppendLog(ctx, "Failed to delete notification history: %v", delErr)
		} else {
			task.AppendLog(ctx, "Deleted %d notification history records (cutoff: %s)", pushHistoryCount, cutoff.Format("2006-01-02 15:04:05"))
		}
	}
	return pushHistoryCount
}

func cleanupHealthEvents(ctx context.Context) int64 {
	task.AppendLog(ctx, "Cleaning up resolved health events; retaining the last 7 days...")
	cutoff := time.Now().UTC().AddDate(0, 0, healthEventRetainDays)
	deleted, err := cpobs.DeleteResolvedHealthEventsBefore(ctx, cutoff)
	switch {
	case err != nil:
		logger.ErrorF(ctx, "Failed to clean up health events: %v", err)
		task.AppendLog(ctx, "Failed to clean up health events: %v", err)
	case deleted == 0:
		task.AppendLog(ctx, "No expired health events require cleanup (cutoff: %s)", cutoff.Format("2006-01-02 15:04:05"))
	default:
		task.AppendLog(ctx, "Deleted %d resolved health events (cutoff: %s)", deleted, cutoff.Format("2006-01-02 15:04:05"))
	}
	return deleted
}

func cleanupInboxMessages(ctx context.Context) int64 {
	task.AppendLog(ctx, "Cleaning up expired inbox messages; retaining the last 90 days...")
	cutoff := time.Now().UTC().AddDate(0, 0, inboxMessageRetainDays)
	deleted, err := cpinbox.CleanupExpired(ctx, cutoff, inboxCleanupBatchSize)
	switch {
	case err != nil:
		logger.ErrorF(ctx, "Failed to clean up inbox messages: %v", err)
		task.AppendLog(ctx, "Failed to clean up inbox messages: %v", err)
	case deleted == 0:
		task.AppendLog(ctx, "No expired inbox messages require cleanup (cutoff: %s)", cutoff.Format("2006-01-02 15:04:05"))
	default:
		task.AppendLog(ctx, "Deleted %d expired inbox messages (cutoff: %s)", deleted, cutoff.Format("2006-01-02 15:04:05"))
	}
	return deleted
}

func cleanupLogs(ctx context.Context) model.TaskExecutionCleanupStats {
	task.AppendLog(ctx, "Cleaning up task execution logs: retaining 3 days for high-frequency tasks and 30 days for low-frequency tasks...")
	taskLogStats, err := task.CleanupTaskExecutionLogs(ctx, time.Now())
	if err != nil {
		task.AppendLog(ctx, "Failed to clean up task execution logs: %v", err)
		logger.ErrorF(ctx, "Failed to clean up task execution logs: %v", err)
	} else {
		task.AppendLog(ctx, "Cleaned up %d task execution logs (%d high-frequency, %d low-frequency)",
			taskLogStats.HighFrequencyDeleted+taskLogStats.LowFrequencyDeleted,
			taskLogStats.HighFrequencyDeleted,
			taskLogStats.LowFrequencyDeleted,
		)
	}

	task.AppendLog(ctx, "Cleaning up expired logs using log database retention and separate short metric retention...")
	summary, err := logstore.CleanupExpired(ctx)
	switch {
	case err != nil:
		logger.ErrorF(ctx, "Failed to clean up expired logs: %v", err)
		task.AppendLog(ctx, "Failed to clean up expired logs: %v", err)
	case summary.Deleted == 0:
		task.AppendLog(ctx, "No expired logs require cleanup (access log retention: %d days; metric retention: %d days)", summary.RetentionDays, summary.MetricRetentionDays)
	default:
		task.AppendLog(ctx, "Log cleanup completed: access log retention %d days, metric retention %d days, deleted %d records", summary.RetentionDays, summary.MetricRetentionDays, summary.Deleted)
	}

	return taskLogStats
}
