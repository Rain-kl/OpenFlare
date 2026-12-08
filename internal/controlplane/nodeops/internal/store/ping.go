// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store persists monitoring task state.
package store

import (
	"context"
	"slices"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

const (
	colClients   = "clients"
	colUpdatedAt = "updated_at"
)

// ListOpenFlarePingTasks returns all ping tasks ordered by weight ASC, id ASC.
func ListOpenFlarePingTasks(ctx context.Context) ([]*OpenFlarePingTask, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []*openFlarePingTaskRow
	if err := conn.Order("weight ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*OpenFlarePingTask, len(rows))
	for i, row := range rows {
		out[i] = (*OpenFlarePingTask)(row)
	}
	return out, nil
}

// GetOpenFlarePingTaskByID returns a single ping task by ID.
func GetOpenFlarePingTaskByID(ctx context.Context, id uint) (*OpenFlarePingTask, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var row openFlarePingTaskRow
	if err := conn.First(&row, id).Error; err != nil {
		return nil, err
	}
	return (*OpenFlarePingTask)(&row), nil
}

// CreateOpenFlarePingTask inserts a ping task and sets its initial weight to its generated ID (Komari behavior).
func CreateOpenFlarePingTask(ctx context.Context, task *OpenFlarePingTask) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		row := (*openFlarePingTaskRow)(task)
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		if task.Weight == 0 {
			task.Weight = int(task.ID)
			if err := tx.Model(row).Update("weight", task.Weight).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateOpenFlarePingTasks batch updates ping tasks in a single transaction.
func UpdateOpenFlarePingTasks(ctx context.Context, tasks []*OpenFlarePingTask) error {
	if len(tasks) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		for _, task := range tasks {
			res := tx.Model(&openFlarePingTaskRow{}).Where("id = ?", task.ID).Updates(map[string]any{
				"name":        task.Name,
				colClients:    task.Clients,
				"all_clients": task.DefaultOn,
				"type":        task.Type,
				"target":      task.Target,
				"interval":    task.Interval,
				colUpdatedAt:  time.Now().UTC(),
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return gorm.ErrRecordNotFound
			}
		}
		return nil
	})
}

// DeleteOpenFlarePingTasks deletes ping tasks by IDs and returns rows deleted.
func DeleteOpenFlarePingTasks(ctx context.Context, ids []uint) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	res := conn.Where("id IN ?", ids).Delete(&openFlarePingTaskRow{})
	return res.RowsAffected, res.Error
}

// ReorderOpenFlarePingTasks validates all IDs exist and updates their weights atomically.
func ReorderOpenFlarePingTasks(ctx context.Context, weights map[uint]int) error {
	if len(weights) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	ids := make([]uint, 0, len(weights))
	for id := range weights {
		ids = append(ids, id)
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		var existing int64
		if err := tx.Model(&openFlarePingTaskRow{}).Where("id IN ?", ids).Count(&existing).Error; err != nil {
			return err
		}
		if int(existing) != len(ids) {
			return gorm.ErrRecordNotFound
		}
		now := time.Now().UTC()
		for id, weight := range weights {
			if err := tx.Model(&openFlarePingTaskRow{}).Where("id = ?", id).Updates(map[string]any{
				"weight":     weight,
				colUpdatedAt: now,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// AttachNodeToDefaultOnPingTasks appends nodeID to all ping tasks with default_on=true (Komari AddDefaultOnClientUUID).
func AttachNodeToDefaultOnPingTasks(ctx context.Context, nodeID string) error {
	if nodeID == "" {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		var tasks []openFlarePingTaskRow
		if err := tx.Where("all_clients = ?", true).Find(&tasks).Error; err != nil {
			if db.IsMissingTableError(err) {
				return nil
			}
			return err
		}
		now := time.Now().UTC()
		for _, task := range tasks {
			if slices.Contains(task.Clients, nodeID) {
				continue
			}
			task.Clients = append(task.Clients, nodeID)
			if err := tx.Model(&openFlarePingTaskRow{}).Where("id = ?", task.ID).Updates(map[string]any{
				colClients:   task.Clients,
				colUpdatedAt: now,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoveNodeFromAllPingTasks removes a deleted nodeID from every ping task's client list.
func RemoveNodeFromAllPingTasks(ctx context.Context, nodeID string) error {
	if nodeID == "" {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		var tasks []openFlarePingTaskRow
		if err := tx.Find(&tasks).Error; err != nil {
			if db.IsMissingTableError(err) {
				return nil
			}
			return err
		}
		now := time.Now().UTC()
		for _, task := range tasks {
			if !slices.Contains(task.Clients, nodeID) {
				continue
			}
			filtered := make(StringSliceJSON, 0, len(task.Clients))
			for _, id := range task.Clients {
				if id != nodeID {
					filtered = append(filtered, id)
				}
			}
			if err := tx.Model(&openFlarePingTaskRow{}).Where("id = ?", task.ID).Updates(map[string]any{
				colClients:   filtered,
				colUpdatedAt: now,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
