// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package repository

import (
	"context"
	"encoding/json"
	"errors"

	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"gorm.io/gorm"
)

// GetOFCPolicy reads the policy through the platform's system configuration cache.
func GetOFCPolicy(ctx context.Context) (model.OFCPolicy, error) {
	var policy model.OFCPolicy
	config, err := GetSystemConfigByKey(db.WithPrimaryReads(ctx), model.ConfigKeyOFCPolicy)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && config.Value == "") {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	if err := json.Unmarshal([]byte(config.Value), &policy); err != nil {
		return model.OFCPolicy{}, err
	}
	return policy, nil
}

// ImportLegacyOFCPolicy replaces the unset migration value once, preserving edits on restart.
func ImportLegacyOFCPolicy(ctx context.Context, policy model.OFCPolicy) error {
	key := model.ConfigKeyOFCPolicy
	current, err := GetAdminSystemConfigByKey(db.WithPrimaryReads(ctx), key)
	if err != nil || current.Value != "" {
		return err
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	value, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	result := db.DB(ctx).Model(&model.SystemConfig{}).Where("key = ? AND value = ''", key).Update("value", string(value))
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	return InvalidateSystemConfigCache(ctx, key)
}
