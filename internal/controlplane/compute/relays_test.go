// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"fmt"
	"testing"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestListEdgeAttachmentsComputesCallKeyOnlyForEdgeScopedReads locks the
// derivation contract: only an Edge-scoped read verifies an attachment proof and
// therefore pays for the per-Compute call key.
func TestListEdgeAttachmentsComputesCallKeyOnlyForEdgeScopedReads(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := context.Background()
		now := time.Now().UTC()
		const ownerID = uint64(42)
		capabilities := fmt.Sprintf("[%q,%q]", protocol.TunnelIngressCapability, protocol.ComputeEdgeIngressCapability)

		edge := fixtures.OpenFlareNode{
			NodeID: "attachment-edge", Name: "Attachment Edge", OwnerUserID: ownerID,
			NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora, AccessToken: "attachment-edge-token",
			IP: "192.0.2.10", TunnelIngressPort: 7443, TunnelIngressLivePort: 7443,
			LastSeenAt: &now, CapabilitiesJSON: capabilities,
		}
		executor := fixtures.OpenFlareNode{
			NodeID: "attachment-compute", Name: "Attachment Compute", OwnerUserID: ownerID,
			NodeType: cpnode.ComputeNodeType, Engine: cpnode.EnginePingora, AccessToken: "attachment-compute-token",
			LastSeenAt: &now,
		}
		require.NoError(t, conn.Create(&edge).Error)
		require.NoError(t, conn.Create(&executor).Error)
		require.NoError(t, conn.Create(&fixtures.ComputeEdgeAttachment{
			ComputeNodeID: executor.ID, EdgeNodeID: edge.ID, ServiceName: "attachment-service",
			Transport: "noise", SessionToken: "attachment-session", LeaseExpiresAt: now.Add(time.Minute),
			RelayVerified: true, ObservedAt: &now,
		}).Error)

		scoped, err := ListEdgeAttachments(ctx, ownerID, edge.ID, now, time.Time{})
		require.NoError(t, err)
		require.Len(t, scoped, 1)
		require.Equal(t, protocol.DirectComputePublicKey(executor.AccessToken), scoped[0].ComputeCallKey)

		unscoped, err := ListEdgeAttachments(ctx, ownerID, 0, now, now.Add(-cpnode.OnlineNodeWindow))
		require.NoError(t, err)
		require.Len(t, unscoped, 1)
		require.Empty(t, unscoped[0].ComputeCallKey)

		topology, err := ListAllEdgeSessions(ctx, now)
		require.NoError(t, err)
		require.Len(t, topology, 1)
		require.Empty(t, topology[0].ComputeCallKey)
	})
}
