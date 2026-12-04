// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package site

import (
	"context"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupZoneTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(&fixtures.Zone{}, &fixtures.ZoneDomain{}, &model.CFPointingMember{}))
	db.SetDB(sqliteDB)
	t.Cleanup(func() { db.SetDB(nil) })
	return sqliteDB
}

func TestReplaceZoneDomainRouteBindingsRejectsForeignDomain(t *testing.T) {
	conn := setupZoneTestDB(t)
	ctx := context.Background()

	zone := fixtures.Zone{Domain: "example.com"}
	require.NoError(t, conn.Create(&zone).Error)
	foreignRouteID := uint(11)
	domain := fixtures.ZoneDomain{
		ZoneID:       zone.ID,
		ProxyRouteID: &foreignRouteID,
		Domain:       "api.example.com",
	}
	require.NoError(t, conn.Create(&domain).Error)

	err := ReplaceZoneDomainRouteBindings(ctx, 12, []uint{domain.ID})
	require.Error(t, err)

	var got fixtures.ZoneDomain
	require.NoError(t, conn.First(&got, domain.ID).Error)
	require.Equal(t, &foreignRouteID, got.ProxyRouteID)
}

func TestReplaceZoneDomainRouteBindingsReplacesCurrentRouteBindings(t *testing.T) {
	conn := setupZoneTestDB(t)
	ctx := context.Background()

	zone := fixtures.Zone{Domain: "example.com"}
	require.NoError(t, conn.Create(&zone).Error)
	routeID := uint(21)
	boundDomain := fixtures.ZoneDomain{ZoneID: zone.ID, ProxyRouteID: &routeID, Domain: "old.example.com"}
	requestedDomain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: "new.example.com"}
	require.NoError(t, conn.Create(&boundDomain).Error)
	require.NoError(t, conn.Create(&requestedDomain).Error)

	require.NoError(t, ReplaceZoneDomainRouteBindings(ctx, routeID, []uint{requestedDomain.ID}))

	var domains []fixtures.ZoneDomain
	require.NoError(t, conn.Order("id asc").Find(&domains).Error)
	require.Len(t, domains, 2)
	require.Nil(t, domains[0].ProxyRouteID)
	require.Equal(t, &routeID, domains[1].ProxyRouteID)
}

func TestListZoneDomainsByRouteID(t *testing.T) {
	conn := setupZoneTestDB(t)
	ctx := context.Background()

	zone := fixtures.Zone{Domain: "example.com"}
	require.NoError(t, conn.Create(&zone).Error)
	routeID := uint(31)
	boundDomain := fixtures.ZoneDomain{ZoneID: zone.ID, ProxyRouteID: &routeID, Domain: "api.example.com"}
	unboundDomain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: "www.example.com"}
	require.NoError(t, conn.Create(&boundDomain).Error)
	require.NoError(t, conn.Create(&unboundDomain).Error)

	domains, err := ListZoneDomainsByRouteID(ctx, routeID)
	require.NoError(t, err)
	require.Len(t, domains, 1)
	require.Equal(t, boundDomain.ID, domains[0].ID)
}

func TestListUnlinkedZoneDomains(t *testing.T) {
	conn := setupZoneTestDB(t)
	ctx := context.Background()

	zoneA := fixtures.Zone{Domain: "example.com"}
	zoneB := fixtures.Zone{Domain: "other.com"}
	require.NoError(t, conn.Create(&zoneA).Error)
	require.NoError(t, conn.Create(&zoneB).Error)

	routeID := uint(42)
	bound := fixtures.ZoneDomain{ZoneID: zoneA.ID, ProxyRouteID: &routeID, Domain: "bound.example.com"}
	unlinkedA := fixtures.ZoneDomain{ZoneID: zoneA.ID, Domain: "idle.example.com"}
	unlinkedB := fixtures.ZoneDomain{ZoneID: zoneB.ID, Domain: "idle.other.com"}
	require.NoError(t, conn.Create(&bound).Error)
	require.NoError(t, conn.Create(&unlinkedA).Error)
	require.NoError(t, conn.Create(&unlinkedB).Error)

	unlinked, err := ListUnlinkedZoneDomainsByZoneID(ctx, zoneA.ID)
	require.NoError(t, err)
	require.Len(t, unlinked, 1)
	require.Equal(t, unlinkedA.ID, unlinked[0].ID)
}
