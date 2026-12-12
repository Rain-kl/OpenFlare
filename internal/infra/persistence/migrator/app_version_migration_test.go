// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAppVersionMigrationsAcrossDialects(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		testAppVersionMigrations(t, sqlite.Open(filepath.Join(t.TempDir(), "versions.db")), dialectSqlite, "goose/sqlite")
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("OPENFLARE_TEST_POSTGRES_DSN"))
		if dsn == "" {
			dsn = strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
		}
		if dsn == "" {
			t.Skip("OPENFLARE_TEST_POSTGRES_DSN / TEST_POSTGRES_DSN is not set")
		}
		testAppVersionMigrations(t, postgres.Open(dsn), dialectPostgres, "goose/postgres")
	})
}

func testAppVersionMigrations(t *testing.T, dialector gorm.Dialector, dialect, directory string) {
	t.Helper()

	database, err := gorm.Open(dialector, &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	if dialect == dialectPostgres {
		schema := fmt.Sprintf("app_versions_%d", time.Now().UnixNano())
		require.NoError(t, database.Exec(`CREATE SCHEMA "`+schema+`"`).Error)
		t.Cleanup(func() { _ = database.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
		require.NoError(t, database.Exec(`SET search_path TO "`+schema+`"`).Error)
	}

	gooseFS, err := fs.Sub(migrationFS, directory)
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.Dialect(dialect), sqlDB, gooseFS)
	require.NoError(t, err)

	_, err = provider.UpTo(context.Background(), 202612100002)
	require.NoError(t, err)

	assert.True(t, database.Migrator().HasTable(&model.AppVersion{}))
	assert.True(t, database.Migrator().HasIndex(&model.AppVersion{}, "idx_w_app_versions_is_applied"))
	assert.True(t, database.Migrator().HasIndex(&model.AppVersion{}, "idx_w_app_versions_is_confirmed"))

	var baseline model.AppVersion
	require.NoError(t, database.Where("version = ?", "4.3.5").First(&baseline).Error)
	assert.True(t, baseline.IsApplied)
	assert.True(t, baseline.IsConfirmed)
}

func TestFreshInstallAndUpgradeVersionStateReconciliation(t *testing.T) {
	t.Run("fresh install marks unapplied and unconfirmed rows applied and confirmed", func(t *testing.T) {
		sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
			DisableForeignKeyConstraintWhenMigrating: true,
		})
		require.NoError(t, err)
		sqlDB, err := sqliteDB.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sqlDB.Close() })

		gooseFS, err := fs.Sub(migrationFS, "goose/sqlite")
		require.NoError(t, err)
		provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, gooseFS)
		require.NoError(t, err)

		ctx := context.Background()
		_, err = provider.UpTo(ctx, 202612100002)
		require.NoError(t, err)

		require.NoError(t, sqliteDB.Create(&model.AppVersion{
			Version:     "4.4.0",
			Title:       "Release 4.4.0",
			IsApplied:   false,
			IsConfirmed: false,
		}).Error)

		require.NoError(t, reconcileFreshInstallVersions(sqlDB, dialectSqlite))

		var row model.AppVersion
		require.NoError(t, sqliteDB.Where("version = ?", "4.4.0").First(&row).Error)
		assert.True(t, row.IsApplied)
		assert.True(t, row.IsConfirmed)
		assert.NotNil(t, row.AppliedAt)
		assert.NotNil(t, row.ConfirmedAt)
	})

	t.Run("upgrade from existing db preserves fresh=false report flag", func(t *testing.T) {
		sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
			DisableForeignKeyConstraintWhenMigrating: true,
		})
		require.NoError(t, err)
		sqlDB, err := sqliteDB.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() {
			db.SetDB(nil)
			_ = sqlDB.Close()
		})

		prevDBEnabled := config.Config.Database.Enabled
		config.Config.Database.Enabled = false
		db.SetDB(sqliteDB)
		t.Cleanup(func() { config.Config.Database.Enabled = prevDBEnabled })

		goose.SetBaseFS(migrationFS)
		require.NoError(t, goose.SetDialect(dialectSqlite))
		require.NoError(t, goose.UpTo(sqlDB, "goose/sqlite", 202612090001))

		report := Migrate()
		assert.True(t, report.Applied)
		assert.False(t, report.FreshInstall)
	})
}
