// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// BuildTunnelRoutingSnapshot compiles the versioned Edge routing resource for one authenticated node.
func BuildTunnelRoutingSnapshot(ctx context.Context, ownerID uint64, edgeID uint, supportsIngress bool) (*protocol.TunnelRoutingSnapshot, error) {
	routing, err := tunnel.ListEdgeRoutes(ctx, ownerID, edgeID, supportsIngress, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	entries := make([]protocol.TunnelEdgeRoutingEntry, 0, len(routing.Tunnels))
	for _, route := range routing.Tunnels {
		entry := protocol.TunnelEdgeRoutingEntry{
			TunnelID: route.ID, TunnelPublicID: route.PublicID, Enabled: true, PreferredTransport: "noise",
		}
		for _, endpoint := range route.Endpoints {
			entry.Relays = append(entry.Relays, protocol.TunnelEdgeRelayEndpoint{
				MeshTarget: endpoint.NodeID, RelayID: protocol.EdgeAttachmentTargetBase + endpoint.EdgeID, RelayPublicID: endpoint.NodeID,
				ValidUntilUnix: endpoint.ValidUntilUnix, PrimaryLink: endpoint.PrimaryLink, IsColocated: endpoint.IsColocated,
				Weight: 100, BestRTTMs: endpoint.BestRTTMs, ActiveConnectors: endpoint.ActiveConnectors,
			})
		}
		entries = append(entries, entry)
	}
	return &protocol.TunnelRoutingSnapshot{
		SchemaVersion: protocol.TunnelContractVersion, GeneratedAtUnix: routing.UpdatedAtUnix, Tunnels: entries,
	}, nil
}
