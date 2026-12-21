// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package logschema installs production migration DDL for isolated store tests.
package logschema

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func requiredHourMigrations(db *gorm.DB) []string {
	var files []string
	if db.Migrator().HasTable("of_node_access_logs") && !db.Migrator().HasTable("of_temporal_evidence") {
		files = append(files, "202612120043_temporal_evidence.sql")
	}
	if db.Migrator().HasTable("of_node_access_logs") && !db.Migrator().HasTable("of_access_hour_store") {
		files = append(files, "202612120010_align_access_hour_storage.sql", "202612120011_initialize_access_hour_source.sql")
	}
	if db.Migrator().HasTable("of_node_access_logs") && !db.Migrator().HasTable("w_access_delivery_receipts") {
		files = append(files, "202612120033_access_delivery_receipts.sql")
	}
	if db.Migrator().HasTable("of_node_metric_snapshots") && !db.Migrator().HasTable("of_node_capacity_hours") {
		files = append(files, "202612120020_create_node_capacity_hours.sql")
	}
	return files
}

// InstallHourSchema adds the real hourly tables to isolated tests that only
// create the raw log models. Migrated databases already have these tables.
func InstallHourSchema(t *testing.T, db *gorm.DB) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	dir := filepath.Join(filepath.Dir(file), "../../../infra/persistence/migrator/goose", db.Name())
	for _, name := range requiredHourMigrations(db) {
		body, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- fixed migration names from this package
		require.NoError(t, err)
		up, _, found := strings.Cut(string(body), "-- +goose Down")
		require.True(t, found)
		if strings.Contains(name, "capacity") && db.Migrator().HasColumn("of_node_metric_snapshots", "capacity_natural_identity") {
			_, up, found = strings.Cut(up, "ALTER TABLE of_node_metric_snapshots ")
			require.True(t, found)
			_, up, found = strings.Cut(up, ";")
			require.True(t, found)
		}
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return tx.Exec(up).Error }))
	}
}
