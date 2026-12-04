// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package config

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

func loadPublicConfigs(ctx context.Context) (map[string]string, error) {
	configs, err := repository.ListVisibleSystemConfigs(ctx)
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
	enabled, err := repository.GetBoolByKey(ctx, model.ConfigKeySearchEngineIndexingEnabled)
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
	return repository.GetIntByKey(ctx, key)
}
