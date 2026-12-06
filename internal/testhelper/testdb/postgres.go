// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package testdb

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

var validSchemaPattern = regexp.MustCompile(`^[a-z0-9_]+$`)

// OpenMigratedPostgres opens an isolated PostgreSQL schema and runs full migrations as the process datastore.
// Tests using it must run serially because it mutates process-wide database configuration.
func OpenMigratedPostgres(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := strings.TrimSpace(os.Getenv("OPENFLARE_TEST_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	}
	if dsn == "" {
		t.Skip("OPENFLARE_TEST_POSTGRES_DSN / TEST_POSTGRES_DSN is not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
		Logger:                                   gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	schema := fmt.Sprintf("testdb_%d", time.Now().UnixNano())
	require.True(t, validSchemaPattern.MatchString(schema), "invalid schema %q", schema)
	require.NoError(t, database.Exec(`CREATE SCHEMA "`+schema+`"`).Error)
	require.NoError(t, database.Exec(`SET search_path TO "`+schema+`"`).Error)

	previousEnabled := config.Config.Database.Enabled
	config.Config.Database.Enabled = true
	db.SetDB(database)
	logstore.ResetForTest()
	t.Cleanup(func() {
		logstore.ResetForTest()
		settings.ResetSystemConfigRAMCacheForTest()
		config.Config.Database.Enabled = previousEnabled
		db.SetDB(nil)
		_ = database.Exec("SET search_path TO public").Error
		_ = database.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error
		require.NoError(t, sqlDB.Close())
	})
	migrator.Migrate()
	return database
}
