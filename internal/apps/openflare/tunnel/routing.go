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

type relayAggregate struct {
	connectors map[string]struct{}
	bestRTTMs  int
}

type scoredRelayEndpoint struct {
	endpoint   protocol.TunnelEdgeRelayEndpoint
	rawBestRTT int
	draining   bool
}

// BuildEdgeTunnelRouting compiles the deterministic tunnel-routing.v1 snapshot for an Edge node.
// Co-located relays on the same node_id are ranked first, followed by non-draining and lowest-RTT relays.
func BuildEdgeTunnelRouting(ctx context.Context, edgeNode *model.OpenFlareNode) (*protocol.TunnelRoutingSnapshot, error) {
	tunnels, err := repository.ListTunnels(ctx)
	if err != nil {
		return nil, err
	}
	relays, err := repository.ListTunnelRelays(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	attachments, err := repository.ListActiveVerifiedAttachments(ctx, now)
	if err != nil {
		return nil, err
	}

	edgeNodeID := ""
	if edgeNode != nil {
		edgeNodeID = strings.TrimSpace(edgeNode.NodeID)
	}
	offlineWindow := resolveRelayOfflineWindow(ctx)
	relayByID := filterOnlineTunnelRelays(relays, now, offlineWindow)
	grouped := groupVerifiedAttachmentsByTunnel(attachments, relayByID)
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
		if !tun.Enabled || tun.IsQuarantined() || (tun.OwnerUserID != 0 && (edgeNode == nil || tun.OwnerUserID != edgeNode.OwnerUserID)) {
			continue
		}
		if ts := tun.UpdatedAt.Unix(); ts > maxStructuralUnix {
			maxStructuralUnix = ts
		}
		endpoints := meshEndpoints[tun.ID]
		if len(endpoints) == 0 {
			endpoints = rankTunnelRelayEndpoints(grouped[tun.ID], relayByID, edgeNodeID)
		}
		entries = append(entries, protocol.TunnelEdgeRoutingEntry{
			TunnelID:           tun.ID,
			TunnelPublicID:     tun.TunnelID,
			Enabled:            tun.Enabled,
			Quarantined:        tun.IsQuarantined(),
			PreferredTransport: tun.PreferredTransport,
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

func filterOnlineTunnelRelays(relays []model.TunnelRelay, now time.Time, offlineWindow time.Duration) map[uint]model.TunnelRelay {
	relayByID := make(map[uint]model.TunnelRelay, len(relays))
	for _, r := range relays {
		if r.IsQuarantined() || r.GatewayPort <= 0 {
			continue
		}
		if r.LastSeenAt == nil || now.Sub(*r.LastSeenAt) > offlineWindow {
			continue
		}
		if strings.TrimSpace(r.GatewayAddr) == "" && strings.TrimSpace(r.PublicAddr) == "" {
			continue
		}
		relayByID[r.ID] = r
	}
	return relayByID
}

func groupVerifiedAttachmentsByTunnel(attachments []model.TunnelAttachment, relayByID map[uint]model.TunnelRelay) map[uint]map[uint]*relayAggregate {
	grouped := make(map[uint]map[uint]*relayAggregate)
	for _, att := range attachments {
		if _, ok := relayByID[att.RelayID]; !ok {
			continue
		}
		byRelay := grouped[att.TunnelID]
		if byRelay == nil {
			byRelay = make(map[uint]*relayAggregate)
			grouped[att.TunnelID] = byRelay
		}
		agg := byRelay[att.RelayID]
		if agg == nil {
			agg = &relayAggregate{
				connectors: make(map[string]struct{}),
				bestRTTMs:  unknownRTTMs,
			}
			byRelay[att.RelayID] = agg
		}
		agg.connectors[att.ConnectorID] = struct{}{}
		if att.RTTMs > 0 && att.RTTMs < agg.bestRTTMs {
			agg.bestRTTMs = att.RTTMs
		}
	}
	return grouped
}

func rankTunnelRelayEndpoints(byRelay map[uint]*relayAggregate, relayByID map[uint]model.TunnelRelay, edgeNodeID string) []protocol.TunnelEdgeRelayEndpoint {
	scored := make([]scoredRelayEndpoint, 0, len(byRelay))
	for relayID, agg := range byRelay {
		relay := relayByID[relayID]
		gateway := protocol.RelayGatewayEndpoint(relay.GatewayAddr, relay.PublicAddr, relay.GatewayPort, relay.GatewayTLS)
		if gateway == nil {
			continue
		}
		isColocated := edgeNodeID != "" && relay.ColocatedEdgeNodeID != "" && relay.ColocatedEdgeNodeID == edgeNodeID
		quantizedRTT := 0
		if agg.bestRTTMs < unknownRTTMs {
			quantizedRTT = quantizeRTT(agg.bestRTTMs)
		}
		scored = append(scored, scoredRelayEndpoint{
			rawBestRTT: agg.bestRTTMs,
			draining:   relay.Draining,
			endpoint: protocol.TunnelEdgeRelayEndpoint{
				RelayID:             relay.ID,
				RelayPublicID:       relay.RelayID,
				GatewayURL:          gateway.String(),
				GatewaySecret:       relay.GatewaySecret,
				ZoneTag:             relay.ZoneTag,
				ColocatedEdgeNodeID: relay.ColocatedEdgeNodeID,
				IsColocated:         isColocated,
				Weight:              relay.Weight,
				BestRTTMs:           quantizedRTT,
				ActiveConnectors:    len(agg.connectors),
			},
		})
	}

	sort.Slice(scored, func(i, j int) bool {
		a, b := scored[i], scored[j]
		if a.endpoint.IsColocated != b.endpoint.IsColocated {
			return a.endpoint.IsColocated
		}
		if a.draining != b.draining {
			return !a.draining
		}
		if a.rawBestRTT != b.rawBestRTT {
			return a.rawBestRTT < b.rawBestRTT
		}
		if a.endpoint.Weight != b.endpoint.Weight {
			return a.endpoint.Weight > b.endpoint.Weight
		}
		return a.endpoint.RelayID < b.endpoint.RelayID
	})

	endpoints := make([]protocol.TunnelEdgeRelayEndpoint, len(scored))
	for i := range scored {
		endpoints[i] = scored[i].endpoint
	}
	return endpoints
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
