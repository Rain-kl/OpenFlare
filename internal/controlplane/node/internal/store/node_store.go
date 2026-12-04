// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package store isolates node and region persistence queries inside internal/controlplane/node.
package store

import (
	"errors"
	"time"

	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	columnNodeID = "node_id"

	// NodeTagRegion identifies node tags that represent compute/tunnel execution regions.
	NodeTagRegion = "region"

	computeRegionTags = `SELECT t.id FROM of_node_tag_bindings AS b
		JOIN of_node_tags AS t ON t.id = b.tag_id
		WHERE b.node_id = n.node_id AND t.owner_user_id = n.owner_user_id AND t.kind = 'region'`

	computeNodeRegion = `COALESCE((` + computeRegionTags + ` ORDER BY t.id LIMIT 1), 0)`
)

// ExecutorRow projects node fields needed for compute executor eligibility and routing.
type ExecutorRow struct {
	ID               uint       `gorm:"column:id"`
	NodeID           string     `gorm:"column:node_id"`
	OwnerUserID      uint64     `gorm:"column:owner_user_id"`
	NodeType         string     `gorm:"column:node_type"`
	Engine           string     `gorm:"column:engine"`
	RegionID         uint       `gorm:"column:region_id"`
	HostFingerprint  string     `gorm:"column:host_fingerprint"`
	InvokeSocket     string     `gorm:"column:compute_invoke_socket"`
	CapabilitiesJSON string     `gorm:"column:capabilities_json"`
	CapacityJSON     string     `gorm:"column:compute_capacity_json"`
	CapacityAt       *time.Time `gorm:"column:compute_capacity_at"`
	LastSeenAt       *time.Time `gorm:"column:last_seen_at"`
	OFCPeerPort      uint16     `gorm:"column:ofc_peer_port"`
	QuarantinedAt    *time.Time `gorm:"column:quarantined_at"`
}

// MeshEdgeRow projects Edge mesh peer metadata.
type MeshEdgeRow struct {
	NodeID           string `gorm:"column:node_id"`
	HostFingerprint  string `gorm:"column:host_fingerprint"`
	CapabilitiesJSON string `gorm:"column:capabilities_json"`
}

// ProbeEndpointRow projects an online compute node for direct connectivity probing.
type ProbeEndpointRow struct {
	ID              uint   `gorm:"column:id"`
	OwnerUserID     uint64 `gorm:"column:owner_user_id"`
	HostFingerprint string `gorm:"column:host_fingerprint"`
	InvokeSocket    string `gorm:"column:compute_invoke_socket"`
	AccessToken     string `gorm:"column:access_token"`
}

// ListeningEdgeRow projects an Edge node listening for inbound Noise attachments.
type ListeningEdgeRow struct {
	ID                uint   `gorm:"column:id"`
	NodeID            string `gorm:"column:node_id"`
	Name              string `gorm:"column:name"`
	IP                string `gorm:"column:ip"`
	TunnelIngressPort uint16 `gorm:"column:tunnel_ingress_port"`
	CapabilitiesJSON  string `gorm:"column:capabilities_json"`
	AccessToken       string `gorm:"column:access_token"`
}

// BasicMetaRow projects non-secret node attributes for cross-domain views and attachment checks.
type BasicMetaRow struct {
	ID                    uint       `gorm:"column:id"`
	NodeID                string     `gorm:"column:node_id"`
	Name                  string     `gorm:"column:name"`
	OwnerUserID           uint64     `gorm:"column:owner_user_id"`
	NodeType              string     `gorm:"column:node_type"`
	Engine                string     `gorm:"column:engine"`
	IP                    string     `gorm:"column:ip"`
	HostFingerprint       string     `gorm:"column:host_fingerprint"`
	QuarantinedAt         *time.Time `gorm:"column:quarantined_at"`
	LastSeenAt            *time.Time `gorm:"column:last_seen_at"`
	TunnelIngressPort     uint16     `gorm:"column:tunnel_ingress_port"`
	TunnelIngressLivePort uint16     `gorm:"column:tunnel_ingress_live_port"`
	CapabilitiesJSON      string     `gorm:"column:capabilities_json"`
}

// GetExecutorRegion resolves a node's single effective execution region ID (0 for main region).
func GetExecutorRegion(ctx context.Context, nodeID uint) (uint, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var regionID uint
	err := conn.Table("of_nodes AS n").Select(computeNodeRegion).Where("n.id = ?", nodeID).Scan(&regionID).Error
	return regionID, err
}

// VerifyActiveExecutorRegion checks active node identity, token, non-quarantine, and returns its region.
func VerifyActiveExecutorRegion(ctx context.Context, nodeID uint, ownerID uint64, accessToken string) (uint, bool, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return 0, false, db.ErrDatabaseNotInitialized
	}
	var row struct {
		RegionID uint `gorm:"column:region_id"`
	}
	err := conn.Table("of_nodes AS n").
		Select(computeNodeRegion+" AS region_id").
		Where("n.id = ? AND n.owner_user_id = ? AND n.access_token = ? AND n.quarantined_at IS NULL", nodeID, ownerID, accessToken).
		Where("n.engine = 'pingora' AND n.node_type IN ('edge_node', 'compute_node')").
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return row.RegionID, true, nil
}

// ListTargetExecutorRows loads candidate executors matching owner, Pingora engine, non-quarantine, and region.
func ListTargetExecutorRows(ctx context.Context, ownerID uint64, regionID uint, ids []uint) ([]ExecutorRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []ExecutorRow
	err := conn.Table("of_nodes AS n").
		Select("n.id, n.engine, n.node_type, n.capabilities_json, n.quarantined_at").
		Where("n.id IN ? AND n.owner_user_id = ? AND n.engine = 'pingora' AND n.quarantined_at IS NULL", ids, ownerID).
		Where(computeNodeRegion+" = ?", regionID).
		Find(&rows).Error
	return rows, err
}

// ErrRegionNotFound indicates the requested owner region tag does not exist.
var ErrRegionNotFound = errors.New("node region not found")

// LockRegionForReference acquires a shared row lock on the owner's region tag within the active transaction.
func LockRegionForReference(ctx context.Context, ownerID uint64, regionID uint) error {
	if regionID == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	var row struct {
		ID uint `gorm:"column:id"`
	}
	err := conn.Table("of_node_tags").
		Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).
		Select("id").
		Where("id = ? AND owner_user_id = ? AND kind = ?", regionID, ownerID, NodeTagRegion).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrRegionNotFound
	}
	return err
}

// ListEligibleComputeExecutors loads eligible requested executors with their effective region IDs.
func ListEligibleComputeExecutors(ctx context.Context, ownerID uint64, nodeIDs []uint) ([]ExecutorRow, error) {
	if ownerID == 0 || len(nodeIDs) == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []ExecutorRow
	err := conn.Table("of_nodes AS n").
		Select("n.id, n.node_id, n.owner_user_id, n.node_type, n.engine, "+computeNodeRegion+" AS region_id, "+
			"n.host_fingerprint, n.compute_invoke_socket, n.capabilities_json, n.compute_capacity_json, "+
			"n.compute_capacity_at, n.last_seen_at, n.ofc_peer_port, n.quarantined_at").
		Where("n.owner_user_id = ? AND n.quarantined_at IS NULL AND n.engine = 'pingora' AND n.node_type IN ('edge_node', 'compute_node')", ownerID).
		Where("n.id IN ?", nodeIDs).
		Order("n.id").
		Find(&rows).Error
	return rows, err
}

// BatchNodeTokens loads raw agent tokens privately for key derivation inside internal/controlplane/node.
func BatchNodeTokens(ctx context.Context, nodeIDs []uint) (map[uint]string, error) {
	tokens := make(map[uint]string, len(nodeIDs))
	if len(nodeIDs) == 0 {
		return tokens, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []struct {
		ID          uint   `gorm:"column:id"`
		AccessToken string `gorm:"column:access_token"`
	}
	if err := conn.Table("of_nodes").Select("id, access_token").Where("id IN ?", nodeIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		tokens[row.ID] = row.AccessToken
	}
	return tokens, nil
}

// ListComputeMeshEdges returns live non-quarantined Edge nodes with OFC enabled on hosts.
func ListComputeMeshEdges(ctx context.Context, ownerID uint64, hosts []string, since time.Time) ([]MeshEdgeRow, error) {
	if ownerID == 0 || len(hosts) == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []MeshEdgeRow
	err := conn.Table("of_nodes").
		Select("node_id, host_fingerprint, capabilities_json").
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL AND ofc_peer_port > 0", ownerID).
		Where("host_fingerprint IN ? AND last_seen_at >= ?", hosts, since).
		Order(columnNodeID).
		Find(&rows).Error
	return rows, err
}

// ListOnlineComputeNodesForProbes returns online non-quarantined Compute nodes belonging to ownerID.
func ListOnlineComputeNodesForProbes(ctx context.Context, ownerID uint64, excludeNodeID uint, since time.Time) ([]ProbeEndpointRow, error) {
	if ownerID == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []ProbeEndpointRow
	err := conn.Table("of_nodes").
		Select("id, owner_user_id, host_fingerprint, compute_invoke_socket, access_token").
		Where("owner_user_id = ? AND id <> ? AND node_type = 'compute_node' AND quarantined_at IS NULL AND last_seen_at >= ?", ownerID, excludeNodeID, since).
		Order("id").
		Find(&rows).Error
	return rows, err
}

// ListListeningEdges returns owner Edge nodes actively listening on their tunnel ingress port.
func ListListeningEdges(ctx context.Context, ownerID uint64, since time.Time, includeAccessToken bool) ([]ListeningEdgeRow, error) {
	if ownerID == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	fields := []string{"id", columnNodeID, "name", "ip", "tunnel_ingress_port", "capabilities_json"}
	if includeAccessToken {
		fields = append(fields, "access_token")
	}
	var rows []ListeningEdgeRow
	err := conn.Table("of_nodes").Select(fields).
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL", ownerID).
		Where("last_seen_at >= ? AND tunnel_ingress_port > 0 AND tunnel_ingress_port = tunnel_ingress_live_port", since).
		Order("id").
		Find(&rows).Error
	return rows, err
}

// ListBasicMetaByIDs returns public node metadata for the requested numeric node IDs.
func ListBasicMetaByIDs(ctx context.Context, nodeIDs []uint) ([]BasicMetaRow, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []BasicMetaRow
	err := conn.Table("of_nodes").
		Select("id, node_id, name, owner_user_id, node_type, engine, ip, host_fingerprint, quarantined_at, last_seen_at, tunnel_ingress_port, tunnel_ingress_live_port, capabilities_json").
		Where("id IN ?", nodeIDs).
		Find(&rows).Error
	return rows, err
}

// UpdateApplySummary records the node's latest application state and returns the prior connectivity fields.
func UpdateApplySummary(ctx context.Context, nodeID, result, version, message string, now time.Time) (model.OpenFlareNode, error) {
	var previous model.OpenFlareNode
	query := db.DB(ctx).Model(&model.OpenFlareNode{}).Where("node_id = ?", nodeID)
	if err := query.Session(&gorm.Session{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Select(columnNodeID, "name", "node_type", "status", "quarantined_at").Take(&previous).Error; err != nil {
		return previous, err
	}
	changes := map[string]any{"status": "online", "last_seen_at": now, "last_error": message}
	if result == "success" {
		changes["current_version"] = version
		changes["last_error"] = ""
	}
	return previous, query.Updates(changes).Error
}

// ListNodes returns all nodes ordered by id desc.
func ListNodes(ctx context.Context) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var nodes []model.OpenFlareNode
	if err := conn.Order("id desc").Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

// ListNodesByNodeIDs returns nodes matching any of nodeIDs.
func ListNodesByNodeIDs(ctx context.Context, nodeIDs []string) ([]model.OpenFlareNode, error) {
	if len(nodeIDs) == 0 {
		return []model.OpenFlareNode{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var nodes []model.OpenFlareNode
	if err := conn.Where("node_id IN ?", nodeIDs).Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

// GetNodeByID loads a single node by numeric primary key.
func GetNodeByID(ctx context.Context, id uint) (*model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var node model.OpenFlareNode
	if err := conn.First(&node, id).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// GetNodeByNodeID loads a single node by its unique node_id slug.
func GetNodeByNodeID(ctx context.Context, nodeID string) (*model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var node model.OpenFlareNode
	if err := conn.Where("node_id = ?", nodeID).First(&node).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// GetNodeByAccessToken loads a single node by its agent access token.
func GetNodeByAccessToken(ctx context.Context, token string) (*model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var node model.OpenFlareNode
	if err := conn.Where("access_token = ?", token).First(&node).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// ListOwnerEdgeNodes returns non-quarantined Pingora Edge nodes owned by ownerID.
func ListOwnerEdgeNodes(ctx context.Context, ownerID uint64) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var nodes []model.OpenFlareNode
	err := conn.
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL", ownerID).
		Order("id").Find(&nodes).Error
	return nodes, err
}
