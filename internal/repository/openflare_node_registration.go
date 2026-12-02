// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CreateOrGetOpenFlareDiscoveryNode inserts an enrollment once, without changing an existing identity.
func CreateOrGetOpenFlareDiscoveryNode(ctx context.Context, node *model.OpenFlareNode) (*model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	if err := WithTunnelPortLock(func() error {
		return conn.Transaction(func(tx *gorm.DB) error {
			result := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: colNodeID}},
				DoNothing: true,
			}).Create(node)
			if result.Error != nil || result.RowsAffected == 0 {
				return result.Error
			}
			return initializeTunnelIngress(tx, node)
		})
	}); err != nil {
		return nil, err
	}
	return GetOpenFlareNodeByNodeID(ctx, node.NodeID)
}
