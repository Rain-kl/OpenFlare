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

// CreateOrGetOpenFlareDiscoveryNode returns the enrollment and whether this call created it.
func CreateOrGetOpenFlareDiscoveryNode(ctx context.Context, node *model.OpenFlareNode) (*model.OpenFlareNode, bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, false, errors.New(errDatabaseNotInitialized)
	}
	inserted := false
	if err := WithTunnelPortLock(func() error {
		return conn.Transaction(func(tx *gorm.DB) error {
			result := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: colNodeID}},
				DoNothing: true,
			}).Create(node)
			if result.Error != nil || result.RowsAffected == 0 {
				return result.Error
			}
			inserted = true
			return initializeTunnelIngress(tx, node)
		})
	}); err != nil {
		return nil, false, err
	}
	if inserted {
		return node, true, nil
	}
	existing, err := GetOpenFlareNodeByNodeID(db.WithPrimaryReads(ctx), node.NodeID)
	return existing, false, err
}
