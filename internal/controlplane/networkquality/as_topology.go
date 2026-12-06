// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package networkquality

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/types"
)

// UpsertOpenFlareASTopologyEdges merges observed AS-to-AS edges into of_as_topology_edges.
func UpsertOpenFlareASTopologyEdges(ctx context.Context, edges []types.ObservedASEdge) error {
	return store.UpsertOpenFlareASTopologyEdges(ctx, edges)
}

// ListOpenFlareASTopologyEdges lists observed AS topology edges ordered by sample count desc.
func ListOpenFlareASTopologyEdges(ctx context.Context, limit int) ([]*OpenFlareASTopologyEdge, error) {
	return store.ListOpenFlareASTopologyEdges(ctx, limit)
}

// ListOpenFlareASTopologyEdgesByASN returns observed AS topology edges connected to the given ASN.
func ListOpenFlareASTopologyEdgesByASN(ctx context.Context, asn uint32) ([]*OpenFlareASTopologyEdge, error) {
	return store.ListOpenFlareASTopologyEdgesByASN(ctx, asn)
}
