// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/pressly/goose/v3"
)

const (
	clickhouseMigrationDir      = "goose/clickhouse"
	clickhouseGooseVersionTable = "goose_clickhouse_version"
	clickhouseBaselineVersion   = int64(202607180005)
)

// clickhouseMigrationFS contains SQL migrations under goose/clickhouse.
//
//go:embed goose/clickhouse/*.sql
var clickhouseMigrationFS embed.FS

// MigrateClickHouse runs goose migrations against ClickHouse when enabled.
func MigrateClickHouse() Report {
	if !config.Config.ClickHouse.Enabled {
		return Report{Backend: "ClickHouse"}
	}

	report, err := runClickHouseMigrations()
	if err != nil {
		log.Fatalf("[ClickHouse] %v\n", err)
	}
	log.Println("[ClickHouse] goose migrate success")
	return report
}

func runClickHouseMigrations() (Report, error) {
	// A full history rewrite can exceed the runtime query timeout.
	opts := db.NewClickHouseOptions(false)
	delete(opts.Settings, "max_execution_time")
	opts.ReadTimeout = max(opts.ReadTimeout, time.Hour)
	sqlDB := clickhouse.OpenDB(opts)
	defer closeClickHouseDB(sqlDB)

	subFS, err := fs.Sub(clickhouseMigrationFS, clickhouseMigrationDir)
	if err != nil {
		return Report{}, fmt.Errorf("get sub fs failed: %w", err)
	}

	provider, err := goose.NewProvider(
		"clickhouse",
		sqlDB,
		subFS,
		goose.WithTableName(clickhouseGooseVersionTable),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return Report{}, fmt.Errorf("create goose provider failed: %w", err)
	}

	ctx := context.Background()
	previousVersion, err := provider.GetDBVersion(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("get goose version failed: %w", err)
	}
	if previousVersion > 0 && previousVersion < clickhouseBaselineVersion {
		return Report{}, fmt.Errorf("ClickHouse schema version %d is older than the v3.5.0 baseline (%d); upgrade to v3.5.0 first", previousVersion, clickhouseBaselineVersion)
	}
	if _, err := provider.Up(ctx); err != nil {
		return Report{}, fmt.Errorf("goose migrate failed: %w", err)
	}
	currentVersion, err := provider.GetDBVersion(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("get migrated goose version failed: %w", err)
	}

	return Report{
		Backend: "ClickHouse",
		Enabled: true,
		Version: currentVersion,
		Applied: currentVersion != previousVersion,
	}, nil
}

func closeClickHouseDB(sqlDB *sql.DB) {
	if err := sqlDB.Close(); err != nil {
		log.Printf("[ClickHouse] close sql db failed: %v\n", err)
	}
}
