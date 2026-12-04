// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"encoding/json"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// GetOFCPolicy reads the policy through the platform's system configuration cache.
func GetOFCPolicy(ctx context.Context) (model.OFCPolicy, error) {
	var policy model.OFCPolicy
	config, err := settings.GetSystemConfigByKey(db.WithPrimaryReads(ctx), model.ConfigKeyOFCPolicy)
	if errors.Is(err, gorm.ErrRecordNotFound) {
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
