// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRuntimeIPGroupTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(&fixtures.OpenFlareWAFIPGroup{}))

	db.SetDB(sqliteDB)
	return func() {
		db.SetDB(nil)
	}
}

func TestListRuntimeIPGroupsReturnsIDOrderedProjection(t *testing.T) {
	cleanup := setupRuntimeIPGroupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	first := &WAFIPGroup{Name: "first", Type: "manual", Enabled: true, IPList: `["192.0.2.1"]`}
	second := &WAFIPGroup{Name: "second", Type: "auto", Enabled: false, IPList: `["192.0.2.2"]`}
	require.NoError(t, CreateWAFIPGroup(ctx, first))
	require.NoError(t, CreateWAFIPGroup(ctx, second))

	// Publication and heartbeat snapshots match this result against their own
	// reference list by position, so the projection must follow ID order.
	groups, err := ListRuntimeIPGroups(ctx, []uint{second.ID, first.ID})
	require.NoError(t, err)
	require.Len(t, groups, 2)
	require.Equal(t, RuntimeIPGroup{
		ID: first.ID, Name: "first", Type: "manual", Enabled: true, IPList: `["192.0.2.1"]`,
	}, groups[0])
	require.Equal(t, second.ID, groups[1].ID)
	require.False(t, groups[1].Enabled)

	// A missing reference shrinks the result instead of shifting positions.
	groups, err = ListRuntimeIPGroups(ctx, []uint{first.ID, second.ID + 100})
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, first.ID, groups[0].ID)

	groups, err = ListRuntimeIPGroups(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, groups)
}
