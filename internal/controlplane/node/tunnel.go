// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// TunnelIngressEdge is a live listener's public addressing and region information.
type TunnelIngressEdge struct {
	ID             uint
	NodeID         string
	Name           string
	IP             string
	Port           uint16
	ProbeSupported bool
	NoisePublicKey string
	regions        []uint
}

// InRegion reports membership in an owner's region. Region 0 encompasses all owner Edges.
func (e TunnelIngressEdge) InRegion(id uint) bool {
	return id == 0 || slices.Contains(e.regions, id)
}

// ListTunnelIngressEdges lists fresh tunnel-capable Edge listeners belonging to ownerID.
func ListTunnelIngressEdges(ctx context.Context, ownerID uint64, now time.Time, includeNoiseKey bool) ([]TunnelIngressEdge, error) {
	now = now.UTC()
	rows, err := store.ListListeningEdges(ctx, ownerID, now.Add(-OnlineNodeWindow), includeNoiseKey)
	if err != nil {
		return nil, err
	}
	out := make([]TunnelIngressEdge, 0, len(rows))
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if !usableIngressAddress(row.ID, row.IP) || !HasCapability(row.CapabilitiesJSON, protocol.TunnelIngressCapability) {
			continue
		}
		edge := TunnelIngressEdge{
			ID:             row.ID,
			NodeID:         row.NodeID,
			Name:           row.Name,
			IP:             row.IP,
			Port:           row.TunnelIngressPort,
			ProbeSupported: HasCapability(row.CapabilitiesJSON, protocol.TunnelIngressProbeCapability),
		}
		if includeNoiseKey {
			_, key, err := protocol.DeriveEdgeTunnelNoiseKeypair(row.AccessToken)
			if err != nil {
				return nil, err
			}
			edge.NoisePublicKey = key
		}
		out = append(out, edge)
		ids = append(ids, row.NodeID)
	}
	regions, err := store.ListOwnerRegionBindings(ctx, ownerID, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].regions = regions[out[i].NodeID]
	}
	return out, nil
}
