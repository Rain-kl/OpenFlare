// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package node

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// UpdateOpenFlareNodeGeoAndASN persists backfilled ASN and geolocation metadata for a node.
func UpdateOpenFlareNodeGeoAndASN(ctx context.Context, node *model.OpenFlareNode) error {
	return store.UpdateOpenFlareNodeGeoAndASN(ctx, node)
}

// ListOpenFlareNodesNeedingGeoOrASN returns nodes with public/non-empty IPs needing ASN or city-level geo backfill.
func ListOpenFlareNodesNeedingGeoOrASN(ctx context.Context, limit int) ([]model.OpenFlareNode, error) {
	return store.ListOpenFlareNodesNeedingGeoOrASN(ctx, limit)
}
