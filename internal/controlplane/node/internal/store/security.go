// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// ChangeSecurity updates node credentials only if the same identity and credential remain current.
func ChangeSecurity(ctx context.Context, id uint, nodeID, previousToken string, changes map[string]any) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	result := conn.Model(&model.OpenFlareNode{}).
		Where("id = ? AND node_id = ? AND access_token = ?", id, nodeID, previousToken).
		Updates(changes)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}
