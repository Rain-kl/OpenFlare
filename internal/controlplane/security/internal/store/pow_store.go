// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm/clause"
)

// ListPoWPolicies returns independently configured site PoW policies.
func ListPoWPolicies(ctx context.Context) ([]model.OpenFlarePoWPolicy, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var policies []model.OpenFlarePoWPolicy
	err := conn.Order("route_id").Find(&policies).Error
	return policies, err
}

// GetPoWPolicy returns a site's stored policy if configured.
func GetPoWPolicy(ctx context.Context, routeID uint) (*model.OpenFlarePoWPolicy, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var policy model.OpenFlarePoWPolicy
	err := conn.Where("route_id = ?", routeID).Take(&policy).Error
	return &policy, err
}

// UpsertPoWPolicyInTx writes a site PoW policy while the caller holds the target route lock in txCtx.
func UpsertPoWPolicyInTx(txCtx context.Context, policy model.OpenFlarePoWPolicy, preserveConfig bool) error {
	tx := db.DB(txCtx)
	if tx == nil {
		return db.ErrDatabaseNotInitialized
	}
	columns := []string{"enabled"}
	if !preserveConfig {
		columns = append(columns, "config")
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "route_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(&policy).Error
}

// DeletePoWPolicyByRouteID removes any PoW policy associated with routeID.
func DeletePoWPolicyByRouteID(ctx context.Context, routeID uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Where("route_id = ?", routeID).Delete(&model.OpenFlarePoWPolicy{}).Error
}
