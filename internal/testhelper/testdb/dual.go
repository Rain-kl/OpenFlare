// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package testdb

import (
	"testing"

	"gorm.io/gorm"
)

// ForEachMigratedDB executes fn against both migrated SQLite and migrated PostgreSQL databases.
// PostgreSQL subtests skip automatically when OPENFLARE_TEST_POSTGRES_DSN / TEST_POSTGRES_DSN is unset.
func ForEachMigratedDB(t *testing.T, fn func(t *testing.T, dialect string, database *gorm.DB)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		fn(t, "sqlite", OpenMigratedSQLite(t))
	})
	t.Run("postgres", func(t *testing.T) {
		fn(t, "postgres", OpenMigratedPostgres(t))
	})
}
