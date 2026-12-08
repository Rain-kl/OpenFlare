// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

// The dedicated broker wrapper writes this unprefixed marker into DB 0.
// It is not a cache key and must survive until reconciliation is complete.
const (
	valkeyRecoveryKey          = "openflare:valkey:recovery"
	valkeyRecoveryPollInterval = 5 * time.Second
	valkeyRecoveryProbeTimeout = 3 * time.Second
	valkeyQuarantinePrefix     = "./.openflare-quarantine."
)

func validateValkeyRecoveryConfig() error {
	cfg := config.Config.Redis
	if db.Redis == nil || cfg.ClusterMode || cfg.MasterName != "" || cfg.DB != 0 || len(cfg.Addrs) != 1 {
		return errors.New("valkey recovery requires a dedicated standalone broker using DB 0")
	}
	return nil
}

func readValkeyRecoveryEvent(ctx context.Context) (string, error) {
	event, err := db.Redis.Get(ctx, valkeyRecoveryKey).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read Valkey recovery event: %w", err)
	}
	suffix, ok := strings.CutPrefix(event, valkeyQuarantinePrefix)
	if !ok || len(suffix) != 6 || strings.IndexFunc(suffix, func(r rune) bool {
		return r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) >= 0 {
		return "", errors.New("invalid Valkey recovery event; refusing reconciliation")
	}
	return event, nil
}

// ReconcileValkeyRecovery runs before the sole fused server starts consumers.
// It records unknown outcomes; it never replays missing external effects.
func ReconcileValkeyRecovery(ctx context.Context) error {
	if err := validateValkeyRecoveryConfig(); err != nil {
		return err
	}
	event, err := readValkeyRecoveryEvent(ctx)
	if err != nil || event == "" {
		return err
	}
	inspector := asynq.NewInspectorFromRedisClient(db.Redis)
	queues, err := inspector.Queues()
	if err != nil {
		return fmt.Errorf("inspect queues after Valkey recovery: %w", err)
	}
	lost, err := reconcileLostExecutions(ctx, inspector, queues, event)
	if err != nil {
		return err
	}

	// Acknowledge only this event, after the SQL updates commit.
	acknowledged, err := db.Redis.Eval(ctx,
		"if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) else return 0 end",
		[]string{valkeyRecoveryKey}, event).Int()
	if err != nil {
		return fmt.Errorf("acknowledge Valkey recovery: %w", err)
	}
	if acknowledged != 1 {
		return errors.New("valkey recovery event changed during reconciliation")
	}
	logger.WarnF(ctx, "[TaskRecovery] Valkey reset %s: %d missing task executions marked failed; outcome unknown, no automatic replay", event, lost)
	return nil
}

func reconcileLostExecutions(ctx context.Context, inspector *asynq.Inspector, queues []string, event string) (int, error) {
	const pageSize = 100
	var after uint64
	var lost int
	for {
		var executions []model.TaskExecution
		err := db.DB(db.WithPrimaryReads(ctx)).Select("id", "task_id", "status").
			Where("id > ? AND status IN ?", after, []model.TaskExecutionStatus{
				model.TaskExecutionStatusPending, model.TaskExecutionStatusRunning,
			}).Order("id ASC").Limit(pageSize).Find(&executions).Error
		if err != nil {
			return lost, fmt.Errorf("list unfinished task executions after Valkey recovery: %w", err)
		}
		for _, execution := range executions {
			if err := ctx.Err(); err != nil {
				return lost, err
			}
			after = execution.ID
			present, err := executionStillQueued(inspector, queues, execution.TaskID)
			if err != nil {
				return lost, err
			}
			if present {
				continue
			}
			if err := markLostExecution(ctx, execution, event); err != nil {
				return lost, err
			}
			lost++
		}
		if len(executions) < pageSize {
			return lost, nil
		}
	}
}

func executionStillQueued(inspector *asynq.Inspector, queues []string, taskID string) (bool, error) {
	for _, queue := range queues {
		info, err := inspector.GetTaskInfo(queue, taskID)
		if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("inspect task %s after Valkey recovery: %w", taskID, err)
		}
		switch info.State {
		case asynq.TaskStateCompleted, asynq.TaskStateArchived:
			// A terminal broker record cannot resume this unfinished SQL execution.
			continue
		default:
			return true, nil
		}
	}
	return false, nil
}

func markLostExecution(ctx context.Context, execution model.TaskExecution, event string) error {
	result := db.DB(ctx).Model(&model.TaskExecution{}).
		Where("id = ? AND status = ?", execution.ID, execution.Status).
		Updates(map[string]any{
			"status":        model.TaskExecutionStatusFailed,
			"retryable":     false,
			"finished_at":   time.Now(),
			"error_message": "Task missing after Valkey recovery (" + event + "); outcome unknown, verify external effects before resubmitting",
		})
	if result.Error != nil {
		return fmt.Errorf("record missing task %s: %w", execution.TaskID, result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("task %s changed during offline recovery", execution.TaskID)
	}
	return nil
}

// WaitForValkeyRecovery detects a reset marker, not an ordinary disconnection.
// The fused service owner cancels its shared lifetime before restarting.
func WaitForValkeyRecovery(ctx context.Context) bool {
	if db.Redis == nil {
		return false
	}
	ticker := time.NewTicker(valkeyRecoveryPollInterval)
	defer ticker.Stop()
	for {
		probe, cancel := context.WithTimeout(ctx, valkeyRecoveryProbeTimeout)
		count, err := db.Redis.Exists(probe, valkeyRecoveryKey).Result()
		cancel()
		if err == nil && count > 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}
