// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package performance

import (
	"context"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestPerformancePolicyLifecycle(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := context.Background()

	policies, _, err := ListPolicies(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, policies)

	var defaultID uint
	for _, p := range policies {
		if p.IsDefault() {
			defaultID = p.ID
			break
		}
	}
	require.NotZero(t, defaultID)
	require.ErrorIs(t, DeletePolicy(ctx, defaultID), ErrInheritedPerformancePolicy)
	require.ErrorIs(t, AssignPolicy(ctx, defaultID, nil), ErrInheritedPerformancePolicy)

	custom := &Policy{
		Name:         "low-latency",
		SettingsJSON: `{"cache_max_object_mib":32}`,
	}
	require.NoError(t, CreatePolicy(ctx, custom))
	require.NotZero(t, custom.ID)

	require.NoError(t, EditSettings(ctx, custom.ID, func(_ string) (string, error) {
		return `{"cache_max_object_mib":64}`, nil
	}))
	require.NoError(t, AssignPolicy(ctx, custom.ID, nil))
	require.NoError(t, DeletePolicy(ctx, custom.ID))
}
