// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

const (
	unknownRTTMs        = 999999
	rttQuantizeStep     = 20
	tunnelExpiryQuantum = 5 * time.Second
)

// BuildEdgeTunnelRouting compiles owner-scoped routes over Edge Mesh.
func BuildEdgeTunnelRouting(ctx context.Context, edgeNode *model.OpenFlareNode) (*protocol.TunnelRoutingSnapshot, error) {
	tunnels, err := repository.ListTunnels(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	attachments, err := repository.ListActiveVerifiedAttachments(ctx, now)
	if err != nil {
		return nil, err
	}

	var meshEndpoints map[uint][]protocol.TunnelEdgeRelayEndpoint
	if edgeNode != nil && edgeNode.OwnerUserID != 0 && edgeNode.HasCapability(protocol.TunnelIngressCapability) {
		meshEndpoints, err = edgeTunnelEndpoints(ctx, edgeNode, tunnels, attachments, now)
		if err != nil {
			return nil, err
		}
	}

	// Sort tunnels deterministically by numeric ID ascending so SHA256 never churns on query order.
	sort.Slice(tunnels, func(i, j int) bool {
		return tunnels[i].ID < tunnels[j].ID
	})

	entries := make([]protocol.TunnelEdgeRoutingEntry, 0, len(tunnels))
	var maxStructuralUnix int64
	for _, tun := range tunnels {
		if !tun.Enabled || tun.IsQuarantined() || edgeNode == nil || tun.OwnerUserID == 0 || tun.OwnerUserID != edgeNode.OwnerUserID {
			continue
		}
		if ts := tun.UpdatedAt.Unix(); ts > maxStructuralUnix {
			maxStructuralUnix = ts
		}
		endpoints := meshEndpoints[tun.ID]
		entries = append(entries, protocol.TunnelEdgeRoutingEntry{
			TunnelID:           tun.ID,
			TunnelPublicID:     tun.TunnelID,
			Enabled:            tun.Enabled,
			Quarantined:        tun.IsQuarantined(),
			PreferredTransport: model.TunnelTransportNoise,
			Relays:             endpoints,
		})
	}

	return &protocol.TunnelRoutingSnapshot{
		SchemaVersion:   protocol.TunnelContractVersion,
		GeneratedAtUnix: maxStructuralUnix,
		Tunnels:         entries,
	}, nil
}

func edgeTunnelEndpoints(ctx context.Context, edge *model.OpenFlareNode, tunnels []model.Tunnel, attachments []model.TunnelAttachment, now time.Time) (map[uint][]protocol.TunnelEdgeRelayEndpoint, error) {
	tunnelsByID := make(map[uint]model.Tunnel)
	for _, tun := range tunnels {
		if tun.RegionID != nil && tun.OwnerUserID == edge.OwnerUserID {
			tunnelsByID[tun.ID] = tun
		}
	}
	routes := make(map[uint][]protocol.TunnelEdgeRelayEndpoint)
	if len(tunnelsByID) == 0 {
		return routes, nil
	}
	nodes, tags, err := listeningTunnelEdges(ctx, edge.OwnerUserID, now)
	if err != nil {
		return nil, err
	}
	nodesByID := make(map[uint]model.OpenFlareNode, len(nodes))
	for _, node := range nodes {
		nodesByID[node.ID] = node
	}
	byTarget := make(map[[2]uint]protocol.TunnelEdgeRelayEndpoint)
	for _, att := range attachments {
		node, listening := nodesByID[att.EdgeNodeID]
		tun, exists := tunnelsByID[att.TunnelID]
		if !listening || !exists || att.RelayVerifiedAt == nil || att.LeaseExpiresAt == nil ||
			!edgeInTunnelRegion(&tun, &node, tags[node.NodeID]) {
			continue
		}
		validUntil := att.LeaseExpiresAt.Truncate(tunnelExpiryQuantum).Unix()
		if validUntil <= now.Unix() {
			continue
		}
		key := [2]uint{att.TunnelID, att.EdgeNodeID}
		item, exists := byTarget[key]
		if !exists {
			item = protocol.TunnelEdgeRelayEndpoint{
				MeshTarget: node.NodeID, RelayID: attachmentTarget(att), RelayPublicID: node.NodeID,
				IsColocated: node.ID == edge.ID, BestRTTMs: unknownRTTMs, Weight: 100,
			}
		}
		item.ValidUntilUnix = max(item.ValidUntilUnix, validUntil)
		item.PrimaryLink = item.PrimaryLink || att.PrimaryLink
		item.ActiveConnectors++
		if att.RTTMs > 0 {
			item.BestRTTMs = min(item.BestRTTMs, quantizeRTT(att.RTTMs))
		}
		byTarget[key] = item
	}
	for key, route := range byTarget {
		routes[key[0]] = append(routes[key[0]], route)
	}
	for _, endpoints := range routes {
		slices.SortFunc(endpoints, compareEdgeTunnelEndpoints)
	}
	return routes, nil
}

func compareEdgeTunnelEndpoints(a, b protocol.TunnelEdgeRelayEndpoint) int {
	if a.IsColocated != b.IsColocated {
		if a.IsColocated {
			return -1
		}
		return 1
	}
	if a.PrimaryLink != b.PrimaryLink {
		if a.PrimaryLink {
			return -1
		}
		return 1
	}
	if a.BestRTTMs != b.BestRTTMs {
		return cmp.Compare(a.BestRTTMs, b.BestRTTMs)
	}
	return strings.Compare(a.MeshTarget, b.MeshTarget)
}

func quantizeRTT(rtt int) int {
	if rtt <= 0 {
		return 0
	}
	q := ((rtt + rttQuantizeStep/2) / rttQuantizeStep) * rttQuantizeStep
	if q == 0 {
		return rttQuantizeStep
	}
	return q
}
