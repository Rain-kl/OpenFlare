// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package orchestrator

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDeleteUnlinkedDomainKeepsDomainAndPointingMembershipConsistent(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		routeID := uint(9)
		domain := fixtures.ZoneDomain{ZoneID: 1, Domain: "idle.example.com", ProxyRouteID: &routeID}
		require.NoError(t, conn.Create(&domain).Error)
		member := model.CFPointingMember{GroupID: 1, ZoneDomainID: domain.ID}
		require.NoError(t, conn.Create(&member).Error)

		removed, err := DeleteUnlinkedDomain(ctx, domain.ZoneID, domain.ID)
		require.NoError(t, err)
		require.False(t, removed)
		require.NoError(t, conn.Model(&domain).Update("proxy_route_id", nil).Error)
		removed, err = DeleteUnlinkedDomain(ctx, domain.ZoneID+1, domain.ID)
		require.NoError(t, err)
		require.False(t, removed)
		bindings, err := pointing.DomainBindingIDs(ctx, []uint{domain.ID})
		require.NoError(t, err)
		require.Equal(t, member.ID, bindings[domain.ID])

		removed, err = DeleteUnlinkedDomain(ctx, domain.ZoneID, domain.ID)
		require.NoError(t, err)
		require.True(t, removed)
		bindings, err = pointing.DomainBindingIDs(ctx, []uint{domain.ID})
		require.NoError(t, err)
		require.Empty(t, bindings)
		require.ErrorIs(t, conn.First(&fixtures.ZoneDomain{}, domain.ID).Error, gorm.ErrRecordNotFound)
	})
}
