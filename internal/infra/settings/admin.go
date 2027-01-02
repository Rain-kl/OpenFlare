// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package settings

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ListAdminSystemConfigs returns all configs, optionally filtered by type.
func ListAdminSystemConfigs(ctx context.Context, configType string) ([]model.SystemConfig, error) {
	query := db.DB(ctx).Order("created_at DESC")
	if configType != "" {
		query = query.Where("type = ?", configType)
	}
	var configs []model.SystemConfig
	if err := query.Find(&configs).Error; err != nil {
		return nil, err
	}
	return configs, nil
}

// GetAdminSystemConfigByKey loads a config directly from PostgreSQL.
func GetAdminSystemConfigByKey(ctx context.Context, key string) (model.SystemConfig, error) {
	var config model.SystemConfig
	if err := db.DB(ctx).Where("key = ?", key).First(&config).Error; err != nil {
		return model.SystemConfig{}, err
	}
	return config, nil
}

// LockSystemConfigByKey loads a config row with its update lock held for the current transaction.
func LockSystemConfigByKey(ctx context.Context, key string) (model.SystemConfig, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return model.SystemConfig{}, errors.New(errDatabaseNotInitialized)
	}
	var config model.SystemConfig
	if err := conn.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Where("key = ?", key).First(&config).Error; err != nil {
		return model.SystemConfig{}, err
	}
	return config, nil
}

// SystemConfigExists reports whether a config key already exists.
func SystemConfigExists(ctx context.Context, key string) (bool, error) {
	var existing model.SystemConfig
	err := db.DB(ctx).Where("key = ?", key).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// CreateSystemConfig persists a new system config row.
func CreateSystemConfig(ctx context.Context, config *model.SystemConfig) error {
	return db.DB(ctx).Create(config).Error
}

// UpdateSystemConfigFields applies partial updates to a system config row inside ctx's connection or transaction.
func UpdateSystemConfigFields(ctx context.Context, config *model.SystemConfig, updates map[string]any) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Model(config).Updates(updates).Error
}

// SaveOrUpdateSystemConfig creates or updates a system config row and invalidates cache.
func SaveOrUpdateSystemConfig(ctx context.Context, key, value string) error {
	return saveOrUpdateSystemConfig(ctx, key, value, configTypeSystem, "")
}

// SaveOrUpdateSystemConfigWithDescription creates or updates a system config row with a description
// and invalidates its cache entry.
func SaveOrUpdateSystemConfigWithDescription(ctx context.Context, key, value, description string) error {
	return saveOrUpdateSystemConfig(ctx, key, value, configTypeSystem, description)
}

// SaveOrUpdateBusinessSystemConfig creates or updates a business config row and invalidates cache.
func SaveOrUpdateBusinessSystemConfig(ctx context.Context, key, value string) error {
	if err := SaveOrUpdateBusinessSystemConfigInTx(ctx, key, value); err != nil {
		return err
	}
	return InvalidateSystemConfigCache(ctx, key)
}

// SaveOrUpdateBusinessSystemConfigInTx creates or updates a business config row without invalidating caches.
// Callers must invalidate caches after the surrounding transaction commits.
func SaveOrUpdateBusinessSystemConfigInTx(ctx context.Context, key, value string) error {
	return saveOrUpdateSystemConfigDB(ctx, key, value, configTypeBusiness, "")
}

func defaultConfigVisibility(key string) int {
	if key == model.ConfigKeyNetworkQualityEnabled {
		return model.ConfigVisibilityVisible
	}
	return model.ConfigVisibilityHidden
}

func saveOrUpdateSystemConfig(ctx context.Context, key, value, configType, description string) error {
	if err := saveOrUpdateSystemConfigDB(ctx, key, value, configType, description); err != nil {
		return err
	}
	return InvalidateSystemConfigCache(ctx, key)
}

func saveOrUpdateSystemConfigDB(ctx context.Context, key, value, configType, description string) error {
	var sc model.SystemConfig
	err := db.DB(ctx).Where("key = ?", key).First(&sc).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	if errors.Is(err, gorm.ErrRecordNotFound) {
		sc = model.SystemConfig{
			Key:         key,
			Value:       value,
			Type:        configType,
			Visibility:  defaultConfigVisibility(key),
			Description: description,
		}
		return db.DB(ctx).Create(&sc).Error
	}
	sc.Value = value
	if description != "" {
		sc.Description = description
	}
	return db.DB(ctx).Save(&sc).Error
}
