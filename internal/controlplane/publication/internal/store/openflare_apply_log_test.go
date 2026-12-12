// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupApplyLogModelTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(&ApplyLogRow{}))

	db.SetDB(sqliteDB)
	return func() {
		db.SetDB(nil)
	}
}

func TestGetLatestOpenFlareApplyLogByNodeID(t *testing.T) {
	cleanup := setupApplyLogModelTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, db.DB(ctx).Create(&ApplyLogRow{
		NodeID:    "node-1",
		Version:   "v1",
		Result:    "success",
		Checksum:  "checksum-1",
		CreatedAt: now.Add(-time.Hour),
	}).Error)
	require.NoError(t, db.DB(ctx).Create(&ApplyLogRow{
		NodeID:    "node-1",
		Version:   "v2",
		Result:    "success",
		Checksum:  "checksum-2",
		CreatedAt: now,
	}).Error)

	latest, err := GetLatestOpenFlareApplyLogByNodeID(ctx, "node-1")
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, "v2", latest.Version)

	missing, err := GetLatestOpenFlareApplyLogByNodeID(ctx, "node-missing")
	require.NoError(t, err)
	assert.Nil(t, missing)
}
