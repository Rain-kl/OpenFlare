// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm/clause"
)

// ListPoWPolicies returns independently configured site PoW policies.
func ListPoWPolicies(ctx context.Context) ([]PoWPolicy, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var policies []PoWPolicy
	err := conn.Model(&powPolicyRow{}).Order("route_id").Find(&policies).Error
	return policies, err
}

// GetPoWPolicy returns a site's stored policy if configured.
func GetPoWPolicy(ctx context.Context, routeID uint) (*PoWPolicy, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var policy PoWPolicy
	err := conn.Model(&powPolicyRow{}).Where("route_id = ?", routeID).Take(&policy).Error
	return &policy, err
}

// UpsertPoWPolicyInTx writes a site PoW policy while the caller holds the target route lock in txCtx.
func UpsertPoWPolicyInTx(txCtx context.Context, policy PoWPolicy, preserveConfig bool) error {
	tx := db.DB(txCtx)
	if tx == nil {
		return db.ErrDatabaseNotInitialized
	}
	columns := []string{"enabled"}
	if !preserveConfig {
		columns = append(columns, "config")
	}
	row := powPolicyRow(policy)
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "route_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(&row).Error
}

// DeletePoWPolicyByRouteID removes any PoW policy associated with routeID.
func DeletePoWPolicyByRouteID(ctx context.Context, routeID uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Where("route_id = ?", routeID).Delete(&powPolicyRow{}).Error
}
