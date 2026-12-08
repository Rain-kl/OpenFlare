// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package nodeops owns node monitoring tasks and latency probe records.
package nodeops

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/nodeops/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// ListOpenFlarePingTasks returns all ping tasks ordered by weight ASC, id ASC.
func ListOpenFlarePingTasks(ctx context.Context) ([]*OpenFlarePingTask, error) {
	return store.ListOpenFlarePingTasks(ctx)
}

// GetOpenFlarePingTaskByID returns a single ping task by ID.
func GetOpenFlarePingTaskByID(ctx context.Context, id uint) (*OpenFlarePingTask, error) {
	return store.GetOpenFlarePingTaskByID(ctx, id)
}

// CreateOpenFlarePingTask inserts a ping task and sets its initial weight to its generated ID (Komari behavior).
func CreateOpenFlarePingTask(ctx context.Context, task *OpenFlarePingTask) error {
	return store.CreateOpenFlarePingTask(ctx, task)
}

// UpdateOpenFlarePingTasks batch updates ping tasks in a single transaction.
func UpdateOpenFlarePingTasks(ctx context.Context, tasks []*OpenFlarePingTask) error {
	return store.UpdateOpenFlarePingTasks(ctx, tasks)
}

// DeleteOpenFlarePingTasks deletes ping tasks by IDs and returns rows deleted.
func DeleteOpenFlarePingTasks(ctx context.Context, ids []uint) (int64, error) {
	return store.DeleteOpenFlarePingTasks(ctx, ids)
}

// ReorderOpenFlarePingTasks validates all IDs exist and updates their weights atomically.
func ReorderOpenFlarePingTasks(ctx context.Context, weights map[uint]int) error {
	return store.ReorderOpenFlarePingTasks(ctx, weights)
}

// AttachNodeToDefaultOnPingTasks appends nodeID to all ping tasks with default_on=true (Komari AddDefaultOnClientUUID).
func AttachNodeToDefaultOnPingTasks(ctx context.Context, nodeID string) error {
	return store.AttachNodeToDefaultOnPingTasks(ctx, nodeID)
}

// RemoveNodeFromAllPingTasks removes a deleted nodeID from every ping task's client list.
func RemoveNodeFromAllPingTasks(ctx context.Context, nodeID string) error {
	return store.RemoveNodeFromAllPingTasks(ctx, nodeID)
}

// InsertOpenFlarePingRecord enqueues a latency probe measurement into the active logstore.
func InsertOpenFlarePingRecord(ctx context.Context, record *model.OpenFlarePingRecord) error {
	s, err := logstore.Active(ctx)
	if err != nil {
		return err
	}
	return s.Observability.InsertPingRecord(ctx, record)
}

// ListOpenFlarePingRecords queries latency probe measurements from the active logstore.
func ListOpenFlarePingRecords(ctx context.Context, nodeID string, taskID uint, since time.Time, limit int) ([]*model.OpenFlarePingRecord, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListPingRecords(ctx, nodeID, taskID, since, limit)
}

// ListRecentOpenFlarePingRecordsByTask returns bounded samples for selected node-task pairs.
func ListRecentOpenFlarePingRecordsByTask(ctx context.Context, tasks map[uint]analyticsmodel.PingTaskWindow, limit int) ([]*model.OpenFlarePingRecord, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListRecentPingRecordsByTask(ctx, tasks, limit)
}

// DeleteOpenFlarePingRecordsByTaskIDs purges latency records belonging to deleted ping tasks.
func DeleteOpenFlarePingRecordsByTaskIDs(ctx context.Context, taskIDs []uint) (int64, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return 0, err
	}
	return s.Observability.DeletePingRecordsByTaskIDs(ctx, taskIDs)
}
