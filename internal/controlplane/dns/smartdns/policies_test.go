// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPolicyLifecycleAndPublishedInputs(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		initial := PolicyInput{Name: "Production"}
		active, err := CreatePolicy(ctx, initial, nil)
		require.NoError(t, err)
		require.NotEmpty(t, active.JDMJSON)
		require.NoError(t, SetDefaultPolicy(ctx, active.ID, nil))
		require.EqualError(t, DeletePolicy(ctx, active.ID), errPolicyDefaultLocked)

		backup, err := CreatePolicy(ctx, PolicyInput{Name: "Backup"}, nil)
		require.NoError(t, err)
		require.NoError(t, SetDefaultPolicy(ctx, backup.ID, nil))
		initial.Enabled = new(false)
		updated, err := UpdatePolicy(ctx, active.ID, initial, nil)
		require.NoError(t, err)
		require.Equal(t, active.Revision+1, updated.Revision)
		require.False(t, updated.IsDefault)
		require.False(t, updated.Enabled)

		published, err := ListSnapshotPolicies(ctx)
		require.NoError(t, err)
		for _, policy := range published {
			require.NotEqual(t, active.ID, policy.ID)
		}
		disabled, err := GetStoredSnapshotPolicy(ctx, active.ID)
		require.NoError(t, err)
		require.Equal(t, updated.JDMJSON, disabled.JDMJSON)

		require.NoError(t, conn.Table("of_dns_policies").Where("id = ?", active.ID).Update("jdm_json", "").Error)
		compiledFallback, err := GetStoredSnapshotPolicy(ctx, active.ID)
		require.NoError(t, err)
		require.Contains(t, compiledFallback.JDMJSON, `"expressionNode"`)

		group := fixtures.CFPointingGroup{Name: "Reference", TargetMode: fixtures.CFPointingTargetModeSmartDNS, SmartDNSPolicyID: &active.ID}
		require.NoError(t, conn.Create(&group).Error)
		require.EqualError(t, DeletePolicy(ctx, active.ID), errPolicyInUse)
		require.NoError(t, conn.Delete(&group).Error)
		require.NoError(t, DeletePolicy(ctx, active.ID))
		_, exists, err := LookupPolicyName(ctx, active.ID)
		require.NoError(t, err)
		require.False(t, exists)
	})
}

func TestCNAMEBindingConflicts(t *testing.T) {
	routes := []protocol.DNSSnapshotDomainRoute{
		{PolicyID: 1, TargetHost: "one.sdns.test", MemberDomains: []string{"www.example.org"}},
		{PolicyID: 2, TargetHost: "two.sdns.test", MemberDomains: []string{"*.other.org"}},
	}
	actions := map[uint][]string{1: {"cdn.example.net"}, 2: {"www.example.org"}}
	require.NoError(t, validateRoutes("sdns.test", actions, routes))
	for _, bad := range []string{"one.sdns.test", "www.example.org", "two.sdns.test", "sub.other.org"} {
		actions[1] = []string{bad}
		require.ErrorContains(t, validateRoutes("sdns.test", actions, routes), "loop")
	}
	routes[0].TargetHost = "sdns.test"
	require.ErrorContains(t, validateRoutes("sdns.test", actions, routes), "delegation")
}
