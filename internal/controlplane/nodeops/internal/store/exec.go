// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store persists execution and monitoring task state.
package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

// CreateOpenFlareExecTask atomically persists a remote execution task and its initial per-node result placeholders.
func CreateOpenFlareExecTask(ctx context.Context, task *OpenFlareExecTask, initialResults []OpenFlareExecTaskResult) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		taskRow := openFlareExecTaskRow{
			TaskID:    task.TaskID,
			Clients:   task.Clients,
			Command:   task.Command,
			CreatedBy: task.CreatedBy,
			CreatedAt: task.CreatedAt,
		}
		if err := tx.Create(&taskRow).Error; err != nil {
			return err
		}
		task.CreatedAt = taskRow.CreatedAt
		if len(initialResults) > 0 {
			resultRows := make([]openFlareExecTaskResultRow, len(initialResults))
			for i := range initialResults {
				resultRows[i] = *(*openFlareExecTaskResultRow)(&initialResults[i])
			}
			if err := tx.Create(&resultRows).Error; err != nil {
				return err
			}
			for i := range resultRows {
				initialResults[i] = *(*OpenFlareExecTaskResult)(&resultRows[i])
			}
		}
		return nil
	})
}

// SaveOpenFlareExecTaskResult updates a node's execution result for a task.
func SaveOpenFlareExecTaskResult(ctx context.Context, taskID, client, result string, exitCode int, finishedAt time.Time) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	res := conn.Model(&openFlareExecTaskResultRow{}).
		Where("task_id = ? AND client = ?", taskID, client).
		Updates(map[string]any{
			"result":      result,
			"exit_code":   exitCode,
			"finished_at": finishedAt.UTC(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// GetOpenFlareExecTaskByID loads one task together with all of its per-node results.
func GetOpenFlareExecTaskByID(ctx context.Context, taskID string) (*OpenFlareExecTask, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var task openFlareExecTaskRow
	if err := conn.Where("task_id = ?", taskID).First(&task).Error; err != nil {
		return nil, err
	}
	var resultRows []openFlareExecTaskResultRow
	if err := conn.Where("task_id = ?", taskID).Order("id ASC").Find(&resultRows).Error; err != nil {
		return nil, err
	}
	results := make([]OpenFlareExecTaskResult, len(resultRows))
	for i := range resultRows {
		results[i] = *(*OpenFlareExecTaskResult)(&resultRows[i])
	}
	return execTaskFromRow(&task, results), nil
}

// ListOpenFlareExecTasks returns recent remote execution tasks with attached per-node results.
func ListOpenFlareExecTasks(ctx context.Context, limit int) ([]*OpenFlareExecTask, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var taskRows []*openFlareExecTaskRow
	if err := conn.Order("created_at DESC").Limit(limit).Find(&taskRows).Error; err != nil {
		return nil, err
	}
	if len(taskRows) == 0 {
		return []*OpenFlareExecTask{}, nil
	}
	taskIDs := make([]string, len(taskRows))
	for i, task := range taskRows {
		taskIDs[i] = task.TaskID
	}
	var resultRows []openFlareExecTaskResultRow
	if err := conn.Where("task_id IN ?", taskIDs).Order("id ASC").Find(&resultRows).Error; err != nil {
		return nil, err
	}
	byTask := make(map[string][]OpenFlareExecTaskResult, len(taskRows))
	for i := range resultRows {
		item := *(*OpenFlareExecTaskResult)(&resultRows[i])
		byTask[item.TaskID] = append(byTask[item.TaskID], item)
	}
	tasks := make([]*OpenFlareExecTask, len(taskRows))
	for i, taskRow := range taskRows {
		rs := byTask[taskRow.TaskID]
		if rs == nil {
			rs = []OpenFlareExecTaskResult{}
		}
		tasks[i] = execTaskFromRow(taskRow, rs)
	}
	return tasks, nil
}

// DeleteOpenFlareExecTask removes a task and its per-node results.
func DeleteOpenFlareExecTask(ctx context.Context, taskID string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("task_id = ?", taskID).Delete(&openFlareExecTaskResultRow{}).Error; err != nil {
			return err
		}
		res := tx.Where("task_id = ?", taskID).Delete(&openFlareExecTaskRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

// DeleteOpenFlareExecTasksBefore removes remote execution tasks and results older than cutoff.
func DeleteOpenFlareExecTasksBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var deleted int64
	err := conn.Transaction(func(tx *gorm.DB) error {
		r1 := tx.Where("created_at < ?", cutoff.UTC()).Delete(&openFlareExecTaskResultRow{})
		if r1.Error != nil {
			return r1.Error
		}
		r2 := tx.Where("created_at < ?", cutoff.UTC()).Delete(&openFlareExecTaskRow{})
		if r2.Error != nil {
			return r2.Error
		}
		deleted = r1.RowsAffected + r2.RowsAffected
		return nil
	})
	return deleted, err
}
