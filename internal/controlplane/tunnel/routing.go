// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel/internal/store"
)

const (
	unknownRTTMs        = 999999
	rttQuantizeStep     = 20
	tunnelExpiryQuantum = 5 * time.Second
)

// EdgeRouting describes the active tunnels visible to an Edge.
type EdgeRouting struct {
	UpdatedAtUnix int64
	Tunnels       []EdgeRoute
}

// EdgeRoute identifies one tunnel and its eligible endpoints in priority order.
type EdgeRoute struct {
	ID        uint
	PublicID  string
	Endpoints []RouteEndpoint
}

// RouteEndpoint describes one live Edge serving a tunnel with verified connector leases.
type RouteEndpoint struct {
	EdgeID           uint
	NodeID           string
	IsColocated      bool
	PrimaryLink      bool
	ValidUntilUnix   int64
	BestRTTMs        int
	ActiveConnectors int
}

// ListEdgeRoutes builds owner-scoped topology for the authenticated Edge.
func ListEdgeRoutes(ctx context.Context, ownerID uint64, edgeID uint, supportsIngress bool, now time.Time) (EdgeRouting, error) {
	routing := EdgeRouting{Tunnels: []EdgeRoute{}}
	if ownerID == 0 {
		return routing, nil
	}
	tunnels, err := store.ListRoutes(ctx, ownerID)
	if err != nil {
		return EdgeRouting{}, err
	}
	regions := make(map[uint]uint)
	for _, tun := range tunnels {
		if tun.QuarantinedAt != nil && !tun.QuarantinedAt.IsZero() {
			continue
		}
		routing.UpdatedAtUnix = max(routing.UpdatedAtUnix, tun.UpdatedAt.Unix())
		routing.Tunnels = append(routing.Tunnels, EdgeRoute{ID: tun.ID, PublicID: tun.TunnelID})
		if supportsIngress && tun.RegionID != nil {
			regions[tun.ID] = *tun.RegionID
		}
	}
	if len(regions) == 0 {
		return routing, nil
	}
	endpoints, err := edgeTunnelEndpoints(ctx, ownerID, edgeID, regions, now)
	if err != nil {
		return EdgeRouting{}, err
	}
	for i := range routing.Tunnels {
		routing.Tunnels[i].Endpoints = endpoints[routing.Tunnels[i].ID]
	}
	return routing, nil
}

func edgeTunnelEndpoints(ctx context.Context, ownerID uint64, edgeID uint, regions map[uint]uint, now time.Time) (map[uint][]RouteEndpoint, error) {
	attachments, err := store.ListVerifiedAttachments(ctx, ownerID, now)
	if err != nil || len(attachments) == 0 {
		return nil, err
	}
	edges, err := node.ListTunnelIngressEdges(ctx, ownerID, now, false)
	if err != nil {
		return nil, err
	}
	nodesByID := make(map[uint]node.TunnelIngressEdge, len(edges))
	for _, edge := range edges {
		nodesByID[edge.ID] = edge
	}
	byTarget := make(map[[2]uint]RouteEndpoint)
	for _, att := range attachments {
		edge, listening := nodesByID[att.EdgeNodeID]
		regionID, exists := regions[att.TunnelID]
		if !listening || !exists || !edge.InRegion(regionID) {
			continue
		}
		validUntil := att.LeaseExpiresAt.Truncate(tunnelExpiryQuantum).Unix()
		if validUntil <= now.Unix() {
			continue
		}
		key := [2]uint{att.TunnelID, att.EdgeNodeID}
		item, exists := byTarget[key]
		if !exists {
			item = RouteEndpoint{EdgeID: edge.ID, NodeID: edge.NodeID, IsColocated: edge.ID == edgeID, BestRTTMs: unknownRTTMs}
		}
		item.ValidUntilUnix = max(item.ValidUntilUnix, validUntil)
		item.PrimaryLink = item.PrimaryLink || att.PrimaryLink
		item.ActiveConnectors++
		if att.RTTMs > 0 {
			item.BestRTTMs = min(item.BestRTTMs, quantizeRTT(att.RTTMs))
		}
		byTarget[key] = item
	}
	routes := make(map[uint][]RouteEndpoint)
	for key, route := range byTarget {
		routes[key[0]] = append(routes[key[0]], route)
	}
	for _, endpoints := range routes {
		slices.SortFunc(endpoints, compareEdgeTunnelEndpoints)
	}
	return routes, nil
}

func compareEdgeTunnelEndpoints(a, b RouteEndpoint) int {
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
	return strings.Compare(a.NodeID, b.NodeID)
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
