// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"strings"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// UpdateOpenFlareNodeGeoAndASN persists backfilled ASN and geolocation metadata for a node.
func UpdateOpenFlareNodeGeoAndASN(ctx context.Context, node *OpenFlareNode) error {
	if node == nil || strings.TrimSpace(node.NodeID) == "" {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	updates := map[string]any{
		"asn":     node.ASN,
		"asn_org": strings.TrimSpace(node.ASNOrg),
	}
	if !node.GeoManualOverride {
		updates["geo_name"] = strings.TrimSpace(node.GeoName)
		updates["geo_latitude"] = node.GeoLatitude
		updates["geo_longitude"] = node.GeoLongitude
		updates["geo_source"] = strings.TrimSpace(node.GeoSource)
	}
	return conn.Model(&openFlareNodeRow{}).
		Where("node_id = ?", strings.TrimSpace(node.NodeID)).
		Updates(updates).Error
}

// ListOpenFlareNodesNeedingGeoOrASN returns nodes with public/non-empty IPs needing ASN or city-level geo backfill.
func ListOpenFlareNodesNeedingGeoOrASN(ctx context.Context, limit int) ([]OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Model(&openFlareNodeRow{}).
		Where("ip <> '' AND (asn = 0 OR (geo_manual_override = ? AND (geo_latitude IS NULL OR geo_longitude IS NULL OR geo_source <> ?)))", false, "city")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []openFlareNodeRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(rows), nil
}
