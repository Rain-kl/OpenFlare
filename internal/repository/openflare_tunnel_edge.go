// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ListListeningTunnelEdges finds the owner's Edge nodes with an observed TCP listener.
func ListListeningTunnelEdges(ctx context.Context, ownerID uint64, since time.Time) ([]model.OpenFlareNode, error) {
	var nodes []model.OpenFlareNode
	err := db.DB(ctx).
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL", ownerID).
		Where("last_seen_at >= ? AND tunnel_ingress_port > 0 AND tunnel_ingress_port = tunnel_ingress_live_port", since).
		Order("id").Find(&nodes).Error
	return nodes, err
}

// ListEdgeAuthorizedTunnelAttachments returns only current grants in the Edge's region scope.
func ListEdgeAuthorizedTunnelAttachments(ctx context.Context, node *model.OpenFlareNode, now time.Time) ([]model.TunnelAttachment, error) {
	var attachments []model.TunnelAttachment
	err := db.DB(ctx).Table("of_tunnel_attachments AS a").Select("a.*").
		Joins("JOIN of_tunnels AS t ON t.id = a.tunnel_id AND t.owner_user_id = ?", node.OwnerUserID).
		Where("a.edge_node_id = ? AND a.lease_expires_at > ? AND a.state IN ?", node.ID, now,
			[]string{model.TunnelAttachmentStateConnecting, model.TunnelAttachmentStateActive, model.TunnelAttachmentStateDraining}).
		Where("t.enabled = ? AND t.quarantined_at IS NULL", true).
		Where(`t.region_id = 0 OR EXISTS (
			SELECT 1 FROM of_node_tag_bindings AS b JOIN of_node_tags AS g ON g.id = b.tag_id
			WHERE b.node_id = ? AND g.id = t.region_id AND g.owner_user_id = t.owner_user_id AND g.kind = ?)`, node.NodeID, model.NodeTagRegion).
		Order("a.id").Scan(&attachments).Error
	return attachments, err
}

// EdgeTunnelService includes the tunnel identity needed to authorize the L4 stream.
type EdgeTunnelService struct {
	model.TunnelService
	TunnelPublicID string
	TunnelToken    string
}

// ListEdgeTunnelServices returns the L4 ports assigned to this Edge or to tunnels attached here.
func ListEdgeTunnelServices(ctx context.Context, node *model.OpenFlareNode, attached []uint) ([]EdgeTunnelService, error) {
	var services []EdgeTunnelService
	query := db.DB(ctx).Table("of_tunnel_services AS s").Select("s.*, t.tunnel_id AS tunnel_public_id, t.access_token AS tunnel_token").
		Joins("JOIN of_tunnels AS t ON t.id = s.tunnel_id AND t.owner_user_id = ? AND t.enabled AND t.quarantined_at IS NULL", node.OwnerUserID)
	if len(attached) > 0 {
		query = query.Where("s.enabled AND (s.edge_node_id = ? OR (s.edge_node_id = 0 AND s.relay_id = 0 AND s.tunnel_id IN ?))", node.ID, attached)
	} else {
		query = query.Where("s.enabled AND s.edge_node_id = ?", node.ID)
	}
	err := query.
		Where(`t.region_id = 0 OR EXISTS (SELECT 1 FROM of_node_tag_bindings AS b JOIN of_node_tags AS g ON g.id = b.tag_id
			WHERE b.node_id = ? AND g.id = t.region_id AND g.owner_user_id = t.owner_user_id AND g.kind = ?)`, node.NodeID, model.NodeTagRegion).
		Order("s.edge_node_id DESC, s.id ASC").Scan(&services).Error
	return services, err
}

// ListTunnelAttachmentEdges returns names for the Edge targets displayed in the console.
func ListTunnelAttachmentEdges(ctx context.Context, ids []uint) ([]model.OpenFlareNode, error) {
	var nodes []model.OpenFlareNode
	err := db.DB(ctx).Select("id", "name", "node_id").Where("id IN ?", ids).Find(&nodes).Error
	return nodes, err
}
