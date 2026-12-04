// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPolicyLifecycleAndPublishedInputs(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		initial := PolicyInput{Name: "Production"}
		active, err := CreatePolicy(ctx, initial)
		require.NoError(t, err)
		require.NotEmpty(t, active.JDMJSON)
		require.NoError(t, SetDefaultPolicy(ctx, active.ID))
		require.EqualError(t, DeletePolicy(ctx, active.ID), errPolicyDefaultLocked)

		backup, err := CreatePolicy(ctx, PolicyInput{Name: "Backup"})
		require.NoError(t, err)
		require.NoError(t, SetDefaultPolicy(ctx, backup.ID))
		initial.Enabled = new(false)
		updated, err := UpdatePolicy(ctx, active.ID, initial)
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

		group := model.CFPointingGroup{Name: "Reference", TargetMode: model.CFPointingTargetModeSmartDNS, SmartDNSPolicyID: &active.ID}
		require.NoError(t, conn.Create(&group).Error)
		require.EqualError(t, DeletePolicy(ctx, active.ID), errPolicyInUse)
		require.NoError(t, conn.Delete(&group).Error)
		require.NoError(t, DeletePolicy(ctx, active.ID))
		_, exists, err := LookupPolicyName(ctx, active.ID)
		require.NoError(t, err)
		require.False(t, exists)
	})
}
