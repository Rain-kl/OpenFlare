// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package upload

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	ofexec "github.com/Rain-kl/OpenFlare/internal/apps/openflare/exec"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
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
	pendingUploadCleanupBatchLimit = 100
)

// SystemCleanupMeta represents the task metadata.
var SystemCleanupMeta = task.TaskMeta{
	Type:         TaskTypeSystemCleanup,
	AsynqTask:    SystemCleanupTask,
	Name:         "System cleanup",
	Description:  "Periodically remove unused uploads, historical notifications and expired task execution logs",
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
	taskLogStats := cleanupLogsAndExec(ctx)

	msg := fmt.Sprintf("System cleanup completed. Removed %d/%d unused uploads, %d notification audit records and %d task execution logs.",
		totalDeleted,
		totalProcessed,
		pushHistoryCount,
		taskLogStats.HighFrequencyDeleted+taskLogStats.LowFrequencyDeleted,
	)
	task.AppendLog(ctx, "%s", msg)
	if err := errors.Join(
		cleanupComputePackages(ctx, time.Now().UTC()),
		cleanupRetiredManagedObjects(ctx),
	); err != nil {
		return nil, err
	}
	return &task.TaskResult{Message: msg}, nil
}

// Leave time for downloads already started by an executor before replacing a target.
const computePackageCleanupGrace = time.Minute

func cleanupComputePackages(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-computePackageCleanupGrace)
	var after uint
	retired := 0
	for {
		items, err := repository.ListObsoleteComputePackages(ctx, now, cutoff, after, pendingUploadCleanupBatchLimit)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			if retired > 0 {
				task.AppendLog(ctx, "Retired %d Compute package references", retired)
			}
			return nil
		}
		count, err := retireComputePackageBatch(ctx, items, now, cutoff)
		if err != nil {
			return err
		}
		retired += count
		after = items[len(items)-1].ID
	}
}

func retireComputePackageBatch(ctx context.Context, items []model.ComputeDeployment, now, cutoff time.Time) (int, error) {
	retired := 0
	for _, item := range items {
		var uploadID uint64
		err := repository.RunInTransaction(ctx, func(tx *gorm.DB) error {
			var err error
			uploadID, err = repository.DetachObsoleteComputePackageTx(tx, item.ProjectID, item.ID, now, cutoff)
			if err != nil || uploadID == 0 {
				return err
			}
			stored, err := repository.GetUploadByIDForUpdateTx(tx, uploadID)
			if err != nil {
				return err
			}
			if stored.Type != ReservedComputeDeploymentType {
				return errors.New("compute package references an unexpected upload type")
			}
			used, err := repository.HasComputeDeploymentUploadTx(tx, uploadID)
			if err != nil || used {
				return err
			}
			_, err = RemoveLockedTx(tx, &stored)
			return err
		})
		if err != nil {
			return retired, fmt.Errorf("retire Compute package %d: %w", item.ID, err)
		}
		if uploadID != 0 {
			retired++
			InvalidateUploadMetaCache(ctx, uploadID)
		}
	}
	return retired, nil
}

func cleanupRetiredManagedObjects(ctx context.Context) error {
	for {
		items, err := repository.ListRetiredManagedUploads(ctx, pendingUploadCleanupBatchLimit)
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
			if err := repository.UpdateUpload(ctx, item, map[string]any{"file_path": ""}); err != nil {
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
		unusedUploads, listErr := repository.ListPendingUploadsOlderThan(ctx, lastID, cutoff, pendingUploadCleanupBatchLimit)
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
			if txErr := repository.RunInTransaction(ctx, func(tx *gorm.DB) error {
				locked, lockErr := repository.GetUploadByIDForUpdateTx(tx, u.ID)
				if lockErr != nil {
					return lockErr
				}
				if locked.Status != model.UploadStatusPending || !locked.CreatedAt.Before(cutoff) {
					return nil
				}
				var removeErr error
				transitioned, removeErr = RemoveLockedTx(tx, &locked)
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
	pushHistoryCount, err := repository.CountPushHistoriesCreatedBefore(ctx, cutoff)
	switch {
	case err != nil:
		task.AppendLog(ctx, "Failed to count notification history for cleanup: %v", err)
	case pushHistoryCount == 0:
		task.AppendLog(ctx, "No notification history requires cleanup (cutoff: %s)", cutoff.Format("2006-01-02 15:04:05"))
	default:
		if _, delErr := repository.DeletePushHistoriesCreatedBefore(ctx, cutoff); delErr != nil {
			task.AppendLog(ctx, "Failed to delete notification history: %v", delErr)
		} else {
			task.AppendLog(ctx, "Deleted %d notification history records (cutoff: %s)", pushHistoryCount, cutoff.Format("2006-01-02 15:04:05"))
		}
	}
	return pushHistoryCount
}

func cleanupLogsAndExec(ctx context.Context) model.TaskExecutionCleanupStats {
	task.AppendLog(ctx, "Cleaning up task execution logs: retaining 3 days for high-frequency tasks and 30 days for low-frequency tasks...")
	taskLogStats, err := repository.CleanupTaskExecutionLogs(ctx, time.Now())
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

	if execDeleted, execErr := ofexec.CleanupExpired(ctx); execErr != nil {
		logger.ErrorF(ctx, "Failed to clean up expired remote execution tasks: %v", execErr)
		task.AppendLog(ctx, "Failed to clean up expired remote execution tasks: %v", execErr)
	} else if execDeleted > 0 {
		task.AppendLog(ctx, "Cleaned up %d expired remote execution records", execDeleted)
	}
	return taskLogStats
}
