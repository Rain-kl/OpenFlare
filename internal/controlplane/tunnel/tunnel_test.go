// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"context"
	"testing"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestTunnelEdgeIngressConflictChecks(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := context.Background()

	ok, err := IngressAvailable(ctx, 0, "edge-1", 1, 8443)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = IngressAvailable(ctx, 1001, "edge-1", 1, 8443)
	require.NoError(t, err)
	require.True(t, ok)

	n := &cpnode.OpenFlareNode{ID: 7, OwnerUserID: 1001, NodeID: "edge-7"}
	conflict, err := EdgeHasRegionConflictWithServices(ctx, 1001, n, []OwnerTunnelServicePortScope{
		{EdgeNodeID: 7},
	})
	require.NoError(t, err)
	require.True(t, conflict)

	zeroRegion := uint(0)
	conflict, err = EdgeHasRegionConflictWithServices(ctx, 1001, n, []OwnerTunnelServicePortScope{
		{EdgeNodeID: 0, TunnelRegionID: &zeroRegion},
	})
	require.NoError(t, err)
	require.True(t, conflict)

	tunnels, err := ListTunnels(ctx)
	require.NoError(t, err)
	require.Empty(t, tunnels)
}
