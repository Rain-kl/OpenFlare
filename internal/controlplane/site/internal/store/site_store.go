// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package store isolates site and route persistence queries inside internal/controlplane/site.
package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// ComputeBindingRow represents a distinct enabled compute project and region referenced by site routes.
type ComputeBindingRow struct {
	ProjectID uint `gorm:"column:project_id"`
	RegionID  uint `gorm:"column:region_id"`
}

// ListEnabledComputeBindings loads enabled compute site bindings for projectIDs.
func ListEnabledComputeBindings(ctx context.Context, projectIDs []uint) ([]ComputeBindingRow, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []ComputeBindingRow
	err := conn.Table("of_proxy_routes").
		Select("DISTINCT compute_project_id AS project_id, compute_region_id AS region_id").
		Where("upstream_type = ? AND enabled = ? AND compute_project_id IN ?", "compute", true, projectIDs).
		Scan(&rows).Error
	return rows, err
}

// CountRoutesByComputeProject counts site proxy routes referencing projectID within the active transaction.
func CountRoutesByComputeProject(ctx context.Context, projectID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var count int64
	err := conn.Table("of_proxy_routes").Where("compute_project_id = ?", projectID).Count(&count).Error
	return count, err
}

// CountRoutesByPagesProject counts all references, including disabled routes.
func CountRoutesByPagesProject(ctx context.Context, projectID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	if !conn.Migrator().HasTable("of_proxy_routes") {
		return 0, nil
	}
	var count int64
	err := conn.Table("of_proxy_routes").Where("pages_project_id = ?", projectID).Count(&count).Error
	return count, err
}
