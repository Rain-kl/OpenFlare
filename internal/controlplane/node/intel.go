// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
)

// UpdateOpenFlareNodeGeoAndASN persists backfilled ASN and geolocation metadata for a node.
func UpdateOpenFlareNodeGeoAndASN(ctx context.Context, node *OpenFlareNode) error {
	return store.UpdateOpenFlareNodeGeoAndASN(ctx, node)
}

// ListOpenFlareNodesNeedingGeoOrASN returns nodes with public/non-empty IPs needing ASN or city-level geo backfill.
func ListOpenFlareNodesNeedingGeoOrASN(ctx context.Context, limit int) ([]OpenFlareNode, error) {
	return store.ListOpenFlareNodesNeedingGeoOrASN(ctx, limit)
}
