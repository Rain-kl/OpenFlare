// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrInvalidSites = errors.New("invalid or duplicate site identifiers")

type PerformancePolicy struct {
	ID           uint
	Name         string
	SettingsJSON string
}

type performancePolicyRow PerformancePolicy

func (performancePolicyRow) TableName() string { return "of_site_performance_policies" }

type PerformanceAssignment struct {
	ID       uint   `json:"id"`
	SiteName string `json:"site_name"`
	PolicyID uint   `json:"policy_id"`
}

func ListPerformancePolicies(ctx context.Context) ([]PerformancePolicy, []PerformanceAssignment, error) {
	var policies []PerformancePolicy
	var sites []PerformanceAssignment
	err := db.WithinReadSnapshot(ctx, func(ctx context.Context) error {
		if err := db.DB(ctx).Model(&performancePolicyRow{}).Order("id").Find(&policies).Error; err != nil {
			return err
		}
		return db.DB(ctx).Model(&proxyRouteRow{}).Select("id, site_name, performance_policy_id AS policy_id").Order("id").Find(&sites).Error
	})
	return policies, sites, err
}

func SavePerformancePolicy(ctx context.Context, policy *PerformancePolicy) error {
	row := (*performancePolicyRow)(policy)
	if row.ID == 0 {
		return db.DB(ctx).Create(row).Error
	}
	result := db.DB(ctx).Model(row).Select("Name", "SettingsJSON").Updates(row)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

func AssignPerformancePolicy(ctx context.Context, id uint, siteIDs []uint) error {
	if len(siteIDs) == 0 {
		return ErrInvalidSites
	}
	return db.WithinTx(ctx, func(ctx context.Context) error {
		tx := db.DB(ctx)
		if id != 0 {
			// Serialize against deletion until every route has been updated.
			if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Take(&performancePolicyRow{}, id).Error; err != nil {
				return err
			}
		}
		result := tx.Model(&proxyRouteRow{}).Where("id IN ?", siteIDs).Update("performance_policy_id", id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(siteIDs)) {
			return ErrInvalidSites
		}
		return nil
	})
}

func DeletePerformancePolicy(ctx context.Context, id uint) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		tx := db.DB(ctx)
		result := tx.Delete(&performancePolicyRow{}, id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.Model(&proxyRouteRow{}).Where("performance_policy_id = ?", id).Update("performance_policy_id", 0).Error
	})
}
