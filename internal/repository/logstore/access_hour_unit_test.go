// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func installAccessHourTestSchema(t *testing.T, d *gorm.DB) {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range []string{"202612110010_align_access_hour_storage.sql", "202612110011_initialize_access_hour_source.sql"} {
		b, e := os.ReadFile(filepath.Join("../../infra/persistence/migrator/goose/sqlite", name))
		require.NoError(t, e)
		files[name] = &fstest.MapFile{Data: b}
	}
	sqlDB, e := d.DB()
	require.NoError(t, e)
	p, e := goose.NewProvider(goose.DialectSQLite3, sqlDB, files, goose.WithDisableGlobalRegistry(true))
	require.NoError(t, e)
	_, e = p.Up(t.Context())
	require.NoError(t, e)
}
