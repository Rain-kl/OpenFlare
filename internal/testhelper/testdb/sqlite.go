// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package testdb sets up databases for integration tests that use real migrations.
package testdb

import (
	"path/filepath"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// OpenMigratedSQLite installs a temporary SQLite database as the process datastore.
// Tests using it must run serially because it changes process-wide configuration.
func OpenMigratedSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	require.NoError(t, db.RegisterSQLiteAddressKey())
	database, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.sqlite")), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	previousEnabled := config.Config.Database.Enabled
	config.Config.Database.Enabled = false
	db.SetDB(database)
	logstore.ResetForTest()
	t.Cleanup(func() {
		logstore.ResetForTest()
		settings.ResetSystemConfigRAMCacheForTest()
		config.Config.Database.Enabled = previousEnabled
		db.SetDB(nil)
		require.NoError(t, sqlDB.Close())
	})
	migrator.Migrate()
	return database
}
