// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package nodeops owns node execution and monitoring tasks.
package nodeops

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/nodeops/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// CreateOpenFlareExecTask atomically persists a remote execution task and its initial per-node result placeholders.
func CreateOpenFlareExecTask(ctx context.Context, task *model.OpenFlareExecTask, initialResults []model.OpenFlareExecTaskResult) error {
	return store.CreateOpenFlareExecTask(ctx, task, initialResults)
}

// SaveOpenFlareExecTaskResult updates a node's execution result for a task.
func SaveOpenFlareExecTaskResult(ctx context.Context, taskID, client, result string, exitCode int, finishedAt time.Time) error {
	return store.SaveOpenFlareExecTaskResult(ctx, taskID, client, result, exitCode, finishedAt)
}

// GetOpenFlareExecTaskByID loads one task together with all of its per-node results.
func GetOpenFlareExecTaskByID(ctx context.Context, taskID string) (*model.OpenFlareExecTask, error) {
	return store.GetOpenFlareExecTaskByID(ctx, taskID)
}

// ListOpenFlareExecTasks returns recent remote execution tasks with attached per-node results.
func ListOpenFlareExecTasks(ctx context.Context, limit int) ([]*model.OpenFlareExecTask, error) {
	return store.ListOpenFlareExecTasks(ctx, limit)
}

// DeleteOpenFlareExecTask removes a task and its per-node results.
func DeleteOpenFlareExecTask(ctx context.Context, taskID string) error {
	return store.DeleteOpenFlareExecTask(ctx, taskID)
}

// DeleteOpenFlareExecTasksBefore removes remote execution tasks and results older than cutoff.
func DeleteOpenFlareExecTasksBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return store.DeleteOpenFlareExecTasksBefore(ctx, cutoff)
}
