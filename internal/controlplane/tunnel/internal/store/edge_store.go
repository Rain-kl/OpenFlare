// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// EdgeTunnelService carries an L4 service binding alongside its parent tunnel token and public ID.
type EdgeTunnelService struct {
	TunnelService
	TunnelPublicID string
	TunnelToken    string
}

// OwnerTunnelServicePortScope summarizes one enabled L4 binding for port conflict validation.
type OwnerTunnelServicePortScope struct {
	ID             uint
	TunnelID       uint
	TunnelRegionID *uint
	EdgeNodeID     uint
}

// ListEdgeAuthorizedTunnelAttachments returns current grants inside the Edge's region scope.
func ListEdgeAuthorizedTunnelAttachments(ctx context.Context, node *cpnode.OpenFlareNode, now time.Time) ([]TunnelAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []tunnelAttachmentRow
	err := conn.Table("of_tunnel_attachments AS a").Select("a.*").
		Joins("JOIN of_tunnels AS t ON t.id = a.tunnel_id AND t.owner_user_id = ?", node.OwnerUserID).
		Where("a.edge_node_id = ? AND a.lease_expires_at > ? AND a.state IN ?", node.ID, now.UTC(),
			[]string{TunnelAttachmentStateConnecting, TunnelAttachmentStateActive, TunnelAttachmentStateDraining}).
		Where("t.enabled = ? AND t.quarantined_at IS NULL", true).
		Where(`t.region_id = 0 OR EXISTS (
			SELECT 1 FROM of_node_tag_bindings AS b JOIN of_node_tags AS g ON g.id = b.tag_id
			WHERE b.node_id = ? AND g.id = t.region_id AND g.owner_user_id = t.owner_user_id AND g.kind = ?)`, node.NodeID, cpnode.NodeTagRegion).
		Order("a.id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return tunnelAttachmentsFromRows(rows), nil
}

// ListEdgeTunnelServices returns L4 ports pinned to edge node or attached tunnels in region scope.
func ListEdgeTunnelServices(ctx context.Context, node *cpnode.OpenFlareNode, attached []uint) ([]EdgeTunnelService, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var services []EdgeTunnelService
	query := conn.Table("of_tunnel_services AS s").Select("s.*, t.tunnel_id AS tunnel_public_id, t.access_token AS tunnel_token").
		Joins("JOIN of_tunnels AS t ON t.id = s.tunnel_id AND t.owner_user_id = ? AND t.enabled AND t.quarantined_at IS NULL", node.OwnerUserID)
	if len(attached) > 0 {
		query = query.Where("s.enabled AND (s.edge_node_id = ? OR (s.edge_node_id = 0 AND s.tunnel_id IN ?))", node.ID, attached)
	} else {
		query = query.Where("s.enabled AND s.edge_node_id = ?", node.ID)
	}
	err := query.
		Where(`t.region_id = 0 OR EXISTS (SELECT 1 FROM of_node_tag_bindings AS b JOIN of_node_tags AS g ON g.id = b.tag_id
			WHERE b.node_id = ? AND g.id = t.region_id AND g.owner_user_id = t.owner_user_id AND g.kind = ?)`, node.NodeID, cpnode.NodeTagRegion).
		Order("s.edge_node_id DESC, s.id ASC").Scan(&services).Error
	return services, err
}

// ListEnabledOwnerTunnelServicesByPort returns active enabled L4 services on the owner's protocol/port.
func ListEnabledOwnerTunnelServicesByPort(ctx context.Context, ownerID uint64, serviceType string, port int, excludeID uint) ([]OwnerTunnelServicePortScope, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []OwnerTunnelServicePortScope
	q := conn.Table("of_tunnel_services AS s").
		Select("s.id, s.tunnel_id, t.region_id AS tunnel_region_id, s.edge_node_id").
		Joins("JOIN of_tunnels AS t ON t.id = s.tunnel_id").
		Where("t.owner_user_id = ? AND t.enabled = ? AND t.quarantined_at IS NULL", ownerID, true).
		Where("s.enabled = ? AND s.service_type = ? AND s.listen_port = ?", true, serviceType, port)
	if excludeID != 0 {
		q = q.Where("s.id <> ?", excludeID)
	}
	err := q.Order("s.id ASC").Scan(&rows).Error
	return rows, err
}
