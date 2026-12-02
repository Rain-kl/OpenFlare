// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"strings"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// UpdateOpenFlareNodeASN updates a node's ASN and ASN organization fields.
func UpdateOpenFlareNodeASN(ctx context.Context, nodeID string, asn uint32, asnOrg string) error {
	trimmed := strings.TrimSpace(nodeID)
	if trimmed == "" {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Model(&model.OpenFlareNode{}).
		Where("node_id = ?", trimmed).
		Updates(map[string]any{
			"asn":     asn,
			"asn_org": strings.TrimSpace(asnOrg),
		}).Error
}

// UpdateOpenFlareNodeGeoAndASN persists backfilled ASN and geolocation metadata for a node.
func UpdateOpenFlareNodeGeoAndASN(ctx context.Context, node *model.OpenFlareNode) error {
	if node == nil || strings.TrimSpace(node.NodeID) == "" {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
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
	return conn.Model(&model.OpenFlareNode{}).
		Where("node_id = ?", strings.TrimSpace(node.NodeID)).
		Updates(updates).Error
}

// ListOpenFlareNodesMissingASN returns nodes with non-empty IP whose ASN has not been resolved yet.
func ListOpenFlareNodesMissingASN(ctx context.Context, limit int) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	q := conn.Model(&model.OpenFlareNode{}).Where("ip <> '' AND asn = 0")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var nodes []model.OpenFlareNode
	if err := q.Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

// ListOpenFlareNodesNeedingGeoOrASN returns nodes with public/non-empty IPs needing ASN or city-level geo backfill.
func ListOpenFlareNodesNeedingGeoOrASN(ctx context.Context, limit int) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	q := conn.Model(&model.OpenFlareNode{}).
		Where("ip <> '' AND (asn = 0 OR (geo_manual_override = ? AND (geo_latitude IS NULL OR geo_longitude IS NULL OR geo_source <> ?)))", false, "city")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var nodes []model.OpenFlareNode
	if err := q.Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}
