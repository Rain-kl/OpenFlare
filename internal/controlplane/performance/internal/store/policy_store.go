// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store isolates performance policy persistence inside internal/controlplane/performance.
package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	assignablePolicy = "(preset_key IS NULL OR preset_key <> ?)"
)

// ErrInheritedPerformancePolicy protects the system policy from deletion and explicit assignment.
var ErrInheritedPerformancePolicy = errors.New("the default performance policy is inherited automatically")

// ListPolicies returns all policies in ID order.
func ListPolicies(ctx context.Context) ([]Policy, error) {
	policies := make([]Policy, 0)
	err := db.DB(ctx).Model(&policyRow{}).Order("id").Find(&policies).Error
	return policies, err
}

// CreatePolicy persists a new performance policy.
func CreatePolicy(ctx context.Context, policy *Policy) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*policyRow)(policy)).Error
}

// UpdatePolicy updates an existing performance policy.
func UpdatePolicy(ctx context.Context, policy *Policy) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	row := (*policyRow)(policy)
	return performancePolicyWrite(conn.Model(row).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "preset_key"}}}).
		Select("Name", "SettingsJSON", "UpdatedAt").Updates(row))
}

// EditSettings reads and updates one policy under its row write lock.
func EditSettings(ctx context.Context, id uint, edit func(string) (string, error)) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		var policy policyRow
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&policy, id).Error; err != nil {
			return err
		}
		next, err := edit(policy.SettingsJSON)
		if err != nil {
			return err
		}
		return tx.Model(&policy).Update("settings_json", next).Error
	})
}

// DeletePolicy removes a non-default policy in the caller's transaction.
func DeletePolicy(ctx context.Context, id uint) error {
	tx := db.DB(ctx)
	result := tx.Where(assignablePolicy, defaultPolicyKey).
		Delete(&policyRow{}, id)
	return explicitPolicyWrite(tx, id, result)
}

// LockAssignablePolicy acquires the same write lock as updates and deletion.
func LockAssignablePolicy(ctx context.Context, id uint) error {
	tx := db.DB(ctx)
	policy := tx.Model(&policyRow{}).Where("id = ?", id).
		Where(assignablePolicy, defaultPolicyKey)
	return explicitPolicyWrite(tx, id, policy.UpdateColumn("updated_at", gorm.Expr("updated_at")))
}

func performancePolicyWrite(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func explicitPolicyWrite(tx *gorm.DB, id uint, result *gorm.DB) error {
	if err := performancePolicyWrite(result); !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var policy policyRow
	if err := tx.Select("preset_key").Take(&policy, id).Error; err != nil {
		return err
	}
	if Policy(policy).IsDefault() {
		return ErrInheritedPerformancePolicy
	}
	return gorm.ErrRecordNotFound
}

// GetSettings reads the assigned policy's settings or the inherited default.
func GetSettings(ctx context.Context, id *uint) (string, error) {
	conn := db.DB(ctx)
	var policy policyRow
	if id != nil {
		err := conn.Select("settings_json").Take(&policy, *id).Error
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return policy.SettingsJSON, err
		}
	}
	err := conn.Select("settings_json").Where("preset_key = ?", defaultPolicyKey).Take(&policy).Error
	return policy.SettingsJSON, err
}
