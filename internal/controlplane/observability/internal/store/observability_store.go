// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store isolates observability persistence inside internal/controlplane/observability.
package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm/clause"
)

// ComputePathObservationRow maps directly to of_compute_path_observations.
type ComputePathObservationRow struct {
	ID             uint      `gorm:"primaryKey"`
	EdgeNodeID     uint      `gorm:"uniqueIndex:idx_of_compute_obs_key;index:idx_of_compute_obs_edge;not null"`
	ComputeNodeID  uint      `gorm:"uniqueIndex:idx_of_compute_obs_key;index:idx_of_compute_obs_compute;not null"`
	PathKind       string    `gorm:"size:16;uniqueIndex:idx_of_compute_obs_key;not null"`
	RelayID        uint      `gorm:"uniqueIndex:idx_of_compute_obs_key;not null;default:0"`
	Source         string    `gorm:"size:16;not null;default:'probe'"`
	Outcome        string    `gorm:"size:32;not null"`
	DiagnosticCode string    `gorm:"size:32;not null"`
	RTTMs          float64   `gorm:"not null;default:0"`
	HTTPCode       int       `gorm:"not null;default:0"`
	Detail         string    `gorm:"type:text;not null;default:''"`
	ObservedAt     time.Time `gorm:"index:idx_of_compute_obs_compute;index:idx_of_compute_obs_edge;not null"`
	CreatedAt      time.Time `gorm:"autoCreateTime"`
	UpdatedAt      time.Time `gorm:"autoUpdateTime"`
}

// TableName returns the database table name.
func (ComputePathObservationRow) TableName() string {
	return "of_compute_path_observations"
}

// UpsertComputePathObservations persists latest Edge-to-Compute path observations.
func UpsertComputePathObservations(ctx context.Context, rows []ComputePathObservationRow) error {
	if len(rows) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "edge_node_id"},
			{Name: "compute_node_id"},
			{Name: "path_kind"},
			{Name: "relay_id"},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"source", "outcome", "diagnostic_code", "rtt_ms", "http_code", "detail", "observed_at", "updated_at",
		}),
	}).Create(&rows).Error
}

// ListComputePathObservations returns persisted Edge-to-Compute path observations newest first.
func ListComputePathObservations(ctx context.Context) ([]ComputePathObservationRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []ComputePathObservationRow
	err := conn.Order("observed_at DESC, id DESC").Find(&rows).Error
	return rows, err
}
