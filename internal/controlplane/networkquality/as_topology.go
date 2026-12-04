// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package networkquality

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/types"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// UpsertOpenFlareASTopologyEdges merges observed AS-to-AS edges into of_as_topology_edges.
func UpsertOpenFlareASTopologyEdges(ctx context.Context, edges []types.ObservedASEdge) error {
	return store.UpsertOpenFlareASTopologyEdges(ctx, edges)
}

// ListOpenFlareASTopologyEdges lists observed AS topology edges ordered by sample count desc.
func ListOpenFlareASTopologyEdges(ctx context.Context, limit int) ([]*model.OpenFlareASTopologyEdge, error) {
	return store.ListOpenFlareASTopologyEdges(ctx, limit)
}

// ListOpenFlareASTopologyEdgesByASN returns observed AS topology edges connected to the given ASN.
func ListOpenFlareASTopologyEdgesByASN(ctx context.Context, asn uint32) ([]*model.OpenFlareASTopologyEdge, error) {
	return store.ListOpenFlareASTopologyEdgesByASN(ctx, asn)
}
