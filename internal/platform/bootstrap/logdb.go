// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

func initLogDatabase(ctx context.Context) {
	if err := validateAndSeedLogDatabase(ctx); err != nil {
		logger.ErrorF(ctx, "[Bootstrap] Log database configuration validation failed: %v", err)
		log.Fatalf("[Bootstrap] Log database configuration validation failed: %v", err)
	}

	// Inject config reader into logstore to avoid logstore <-> repository import cycle.
	logstore.SetConfigReader(func(ctx context.Context, key string) (string, error) {
		cfg, err := settings.GetSystemConfigByKey(ctx, key)
		if err != nil {
			return "", err
		}
		return cfg.Value, nil
	})
	logstore.Init(ctx)
}

// validateAndSeedLogDatabase checks consistency between persisted log_database marker and startup config,
// seeding the marker on first startup.
func validateAndSeedLogDatabase(ctx context.Context) error {
	cfg, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyLogDatabase)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("failed to read log database configuration: %w", err)
	}
	current := cfg.Value
	if current == "" {
		current = "sqlite"
		if config.Config.Database.Enabled {
			current = "postgres"
		}
		if config.Config.ClickHouse.Enabled {
			current = "clickhouse"
		}
		if err := settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, current); err != nil {
			return fmt.Errorf("failed to initialize log database configuration: %w", err)
		}
		return nil
	}
	switch current {
	case "clickhouse":
		if !config.Config.ClickHouse.Enabled {
			return errors.New("the log database is ClickHouse, but ClickHouse is disabled. Re-enable ClickHouse and start the server, then run the Switch log database task to migrate to PostgreSQL/SQLite before disabling ClickHouse")
		}
	case "postgres":
		if !config.Config.Database.Enabled {
			return errors.New("the log database is PostgreSQL, but PostgreSQL is disabled and SQLite is the primary database. Run the Switch log database task to migrate to SQLite, or enable PostgreSQL")
		}
	case "sqlite":
		if config.Config.Database.Enabled {
			return errors.New("the log database is SQLite, but PostgreSQL is the primary database. Run the Switch log database task to migrate to PostgreSQL")
		}
	default:
		return fmt.Errorf("unknown log database configuration: %s", current)
	}
	return nil
}
