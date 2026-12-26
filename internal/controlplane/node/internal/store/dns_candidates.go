// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// ListDNSCandidateRows preserves the node ordering used in SmartDNS snapshots.
func ListDNSCandidateRows(ctx context.Context) ([]OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []openFlareNodeRow
	err := conn.Table("of_nodes").
		Select("node_id, name, ip, ip_manual_override, ipv4_override, ipv6_override, capabilities_json, status, owner_user_id, quarantined_at, last_seen_at, asn, geo_latitude, geo_longitude, "+
			"capacity_bandwidth_mbps, capacity_connections, capacity_weight, edge_connections").
		Where("node_type IN ?", []string{"edge_node", ""}).Order("id DESC").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(rows), nil
}

// RoutingTagRow projects the values required to resolve a DNS routing tag.
type RoutingTagRow struct {
	NodeID         string
	TagID          uint
	OwnerUserID    uint64
	Slug           string
	Name           string
	DefaultWeight  float64
	WeightOverride *float64
}

// ListRoutingTags reads tag bindings in assignment order for stable DNS snapshots.
func ListRoutingTags(ctx context.Context, nodeIDs []string) ([]RoutingTagRow, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []RoutingTagRow
	err := tagBindingsForNodes(conn, nodeIDs).
		Select("b.node_id, b.tag_id, t.owner_user_id, t.slug, t.name, t.default_weight, b.weight_override").
		Order("b.id ASC").Scan(&rows).Error
	return rows, err
}
