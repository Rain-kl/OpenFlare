// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

func loadPublicConfigs(ctx context.Context) (map[string]string, error) {
	configs, err := settings.ListVisibleSystemConfigs(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[Config] Failed to load public system configs: %v", err)
		return nil, errors.New(errPublicConfigLoadFailed)
	}

	resp := make(map[string]string, len(configs))
	for _, cfg := range configs {
		resp[cfg.Key] = cfg.Value
	}
	return resp, nil
}

func buildRobotsTXT(ctx context.Context) string {
	enabled, err := settings.GetBoolByKey(ctx, model.ConfigKeySearchEngineIndexingEnabled)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[Config] Failed to read %s, disallowing indexing: %v", model.ConfigKeySearchEngineIndexingEnabled, err)
		}
		return "User-Agent: *\nDisallow: /\n"
	}
	if enabled {
		return "User-Agent: *\nAllow: /\n"
	}
	return "User-Agent: *\nDisallow: /\n"
}

// IntValue reads an integer setting through the system configuration cache.
func IntValue(ctx context.Context, key string) (int, error) {
	return settings.GetIntByKey(ctx, key)
}
