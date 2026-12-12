// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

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

// InstallHourSchema adds the real hourly tables to isolated tests that only
// create the raw log models. Migrated databases already have these tables.
func InstallHourSchema(t *testing.T, db *gorm.DB) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	dir := filepath.Join(filepath.Dir(file), "../../../infra/persistence/migrator/goose", db.Name())
	for _, name := range []string{"202612120010_align_access_hour_storage.sql", "202612120011_initialize_access_hour_source.sql"} {
		body, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		up, _, found := strings.Cut(string(body), "-- +goose Down")
		require.True(t, found)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return tx.Exec(up).Error }))
	}
}
