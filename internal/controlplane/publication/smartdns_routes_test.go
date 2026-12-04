// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package publication

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSmartDNSDomainRoutesKeepPublicationOrderAndIgnoreStaleMembers(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		policyID := uint(7)
		enabled := model.CFPointingGroup{
			Name: "Mapped", TargetMode: model.CFPointingTargetModeSmartDNS,
			SmartDNSPolicyID: &policyID, SmartDNSTargetHost: " App.Edge.Example. ", Enabled: true,
		}
		empty := enabled
		empty.Name, empty.SmartDNSTargetHost = "Empty", "empty.edge.example"
		disabled := enabled
		disabled.Name, disabled.Enabled = "Disabled", false
		require.NoError(t, conn.Create([]*model.CFPointingGroup{&enabled, &empty, &disabled}).Error)
		first := fixtures.ZoneDomain{ZoneID: 1, Domain: " First.Example. "}
		second := fixtures.ZoneDomain{ZoneID: 1, Domain: "second.example"}
		require.NoError(t, conn.Create([]*fixtures.ZoneDomain{&first, &second}).Error)
		require.NoError(t, conn.Create([]model.CFPointingMember{
			{GroupID: enabled.ID, ZoneDomainID: second.ID},
			{GroupID: enabled.ID, ZoneDomainID: 99999},
			{GroupID: enabled.ID, ZoneDomainID: first.ID},
		}).Error)

		routes, err := ListSmartDNSDomainRoutes(t.Context())
		require.NoError(t, err)
		require.Equal(t, []protocol.DNSSnapshotDomainRoute{
			{TargetHost: "empty.edge.example", PolicyID: policyID, GroupID: empty.ID, MemberDomains: []string{}},
			{TargetHost: "app.edge.example", PolicyID: policyID, GroupID: enabled.ID, MemberDomains: []string{"second.example", "first.example"}},
		}, routes)
	})
}
