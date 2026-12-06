// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
)

const (
	cleanupTaskName = "openflare:automation_cleanup"
	cleanupTaskType = "of_automation_cleanup"
)

type cleanupHandler struct{}

func (cleanupHandler) Execute(ctx context.Context, _ []byte) (*task.TaskResult, error) {
	now := time.Now().UTC()
	task.AppendLog(ctx, "Cleaning expired automation reservations and audit records")
	keys, keyErr := store.PruneIdempotency(ctx, now)
	audits, auditErr := store.PruneAudit(ctx, now.Add(-auditRetention))
	summary := fmt.Sprintf("Removed %d reservations and %d audit records", keys, audits)
	task.AppendLog(ctx, "%s", summary)
	if err := errors.Join(keyErr, auditErr); err != nil {
		return nil, err
	}
	return &task.TaskResult{Message: summary}, nil
}

// RegisterTasks registers the scheduled automation history cleanup.
func RegisterTasks() {
	task.RegisterAll(task.Definition{
		Type: cleanupTaskName, Handler: cleanupHandler{},
		Meta: task.TaskMeta{
			Type: cleanupTaskType, AsynqTask: cleanupTaskName, Name: "OpenFlare automation history cleanup",
			Description: "Remove expired automation idempotency reservations and audit records",
			Queue:       task.QueueDefault, MaxRetry: task.DefaultMaxRetry, Retryable: true,
		},
	})
}
