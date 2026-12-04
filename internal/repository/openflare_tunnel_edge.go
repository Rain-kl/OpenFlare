// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"slices"
	"sync"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

var tunnelPortMu sync.Mutex

// WithTunnelPortLock serializes L4 service and Edge ingress port conflict validation and writes.
func WithTunnelPortLock(fn func() error) error {
	tunnelPortMu.Lock()
	defer tunnelPortMu.Unlock()
	return fn()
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
		query = query.Where("s.enabled AND (s.edge_node_id = ? OR (s.edge_node_id = 0 AND s.tunnel_id IN ?))", node.ID, attached)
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

// ListOwnerEdgeNodes returns non-quarantined Pingora Edge nodes owned by ownerID.
func ListOwnerEdgeNodes(ctx context.Context, ownerID uint64) ([]model.OpenFlareNode, error) {
	var nodes []model.OpenFlareNode
	err := db.DB(ctx).
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL", ownerID).
		Order("id").Find(&nodes).Error
	return nodes, err
}

// OwnerTunnelServicePortScope summarizes one enabled L4 binding for port conflict checks.
type OwnerTunnelServicePortScope struct {
	ID             uint
	TunnelID       uint
	TunnelRegionID *uint
	EdgeNodeID     uint
}

// ListEnabledOwnerTunnelServicesByPort returns enabled L4 services on active tunnels scoped to owner, protocol, and port.
func ListEnabledOwnerTunnelServicesByPort(ctx context.Context, ownerID uint64, serviceType string, port int, excludeID uint) ([]OwnerTunnelServicePortScope, error) {
	return listEnabledOwnerTunnelServicesByPort(db.DB(ctx), ownerID, serviceType, port, excludeID)
}

func listEnabledOwnerTunnelServicesByPort(conn *gorm.DB, ownerID uint64, serviceType string, port int, excludeID uint) ([]OwnerTunnelServicePortScope, error) {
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

// EdgeHasRegionConflictWithServices reports whether node is bound or reached by any scoped floating service.
func EdgeHasRegionConflictWithServices(ctx context.Context, ownerID uint64, node *model.OpenFlareNode, services []OwnerTunnelServicePortScope) (bool, error) {
	return edgeHasRegionConflictWithServices(db.DB(ctx), ownerID, node, services)
}

func edgeHasRegionConflictWithServices(conn *gorm.DB, ownerID uint64, node *model.OpenFlareNode, services []OwnerTunnelServicePortScope) (bool, error) {
	var nodeTags []model.NodeTagSummary
	loadedTags := false
	for _, svc := range services {
		if svc.EdgeNodeID == node.ID {
			return true, nil
		}
		if svc.EdgeNodeID != 0 || svc.TunnelRegionID == nil {
			continue
		}
		if *svc.TunnelRegionID == 0 {
			return true, nil
		}
		if !loadedTags {
			tagsByNode, err := listNodeTagSummariesByNodeIDs(conn, []string{node.NodeID})
			if err != nil {
				return false, err
			}
			nodeTags = tagsByNode[node.NodeID]
			loadedTags = true
		}
		if slices.ContainsFunc(nodeTags, func(tag model.NodeTagSummary) bool {
			return tag.Kind == model.NodeTagRegion && tag.TagID == *svc.TunnelRegionID && tag.OwnerUserID == ownerID
		}) {
			return true, nil
		}
	}
	return false, nil
}

func initializeTunnelIngress(tx *gorm.DB, node *model.OpenFlareNode) error {
	if node.NodeType != model.OpenFlareEdgeNodeType || node.Engine != "pingora" || node.TunnelIngressPort != 0 {
		return nil
	}
	available, err := defaultTunnelIngressAvailable(tx, node, model.DefaultTunnelIngressPort)
	if err != nil || !available {
		return err
	}
	node.TunnelIngressPort = model.DefaultTunnelIngressPort
	return tx.Model(node).UpdateColumn("tunnel_ingress_port", node.TunnelIngressPort).Error
}

// TunnelIngressAvailable checks whether a new Edge can reserve its default ingress listener.
func TunnelIngressAvailable(ctx context.Context, ownerID uint64, nodeID string, id uint, port uint16) (bool, error) {
	node := model.OpenFlareNode{ID: id, OwnerUserID: ownerID, NodeID: nodeID}
	return defaultTunnelIngressAvailable(db.DB(ctx), &node, port)
}

func defaultTunnelIngressAvailable(conn *gorm.DB, node *model.OpenFlareNode, port uint16) (bool, error) {
	if node.OwnerUserID == 0 {
		return true, nil
	}
	services, err := listEnabledOwnerTunnelServicesByPort(conn, node.OwnerUserID, model.TunnelTransportTCP, int(port), 0)
	if err != nil {
		return false, err
	}
	conflict, err := edgeHasRegionConflictWithServices(conn, node.OwnerUserID, node, services)
	return err == nil && !conflict, err
}
