// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

const (
	openFlareNodeStatusOnline   = "online"
	openFlareApplyResultSuccess = "success"
	ofcEndpointColumns          = "node_id, ip, ofc_peer_port, ofc_peer_certificate"
)

// SingleOpenFlareOwner returns the only active administrator, when there is one.
func SingleOpenFlareOwner(ctx context.Context) (uint64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, errors.New(errDatabaseNotInitialized)
	}
	const uniqueAdminQueryLimit = 2
	var ids []uint64
	err := conn.Model(&model.User{}).Where("is_active = ? AND is_admin = ? AND username <> ?", true, true, "system").
		Limit(uniqueAdminQueryLimit).Pluck("id", &ids).Error
	if err != nil || len(ids) != 1 {
		return 0, err
	}
	return ids[0], nil
}

// ListOpenFlareNodes returns all nodes ordered by id desc.
func ListOpenFlareNodes(ctx context.Context) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var nodes []model.OpenFlareNode
	if err := conn.Order("id desc").Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

// ListOpenFlareNodesByNodeIDs returns nodes matching the given node ids.
func ListOpenFlareNodesByNodeIDs(ctx context.Context, nodeIDs []string) ([]model.OpenFlareNode, error) {
	if len(nodeIDs) == 0 {
		return []model.OpenFlareNode{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var nodes []model.OpenFlareNode
	if err := conn.Where("node_id IN ?", nodeIDs).Find(&nodes).Error; err != nil {
		return nil, err
	}
	return nodes, nil
}

// ListOpenFlareOFCNeighbors returns the live members on either side of a node's ID.
func ListOpenFlareOFCNeighbors(ctx context.Context, node *model.OpenFlareNode, since time.Time) ([]model.OpenFlareNode, error) {
	return listOpenFlareOFCWindow(ctx, node, since, OFCNeighborsPerSide, ofcEndpointColumns)
}

// OFCNeighborsPerSide is the degree allowance on each side of an ordered OFC member.
const OFCNeighborsPerSide = 2

// ListOpenFlareOFCGraphWindow includes the nearest members reachable within two hops.
func ListOpenFlareOFCGraphWindow(ctx context.Context, node *model.OpenFlareNode, since time.Time) ([]model.OpenFlareNode, error) {
	const maxGraphHops = 2
	return listOpenFlareOFCWindow(ctx, node, since, maxGraphHops*OFCNeighborsPerSide,
		ofcGraphColumns)
}

// ListOpenFlareOFCGraphNeighbors includes link reports for a remote first-hop neighbor.
func ListOpenFlareOFCGraphNeighbors(ctx context.Context, node *model.OpenFlareNode, since time.Time) ([]model.OpenFlareNode, error) {
	return listOpenFlareOFCWindow(ctx, node, since, OFCNeighborsPerSide, ofcGraphColumns)
}

// ListOpenFlareOFCThreeHopWindow bounds the candidates for extended graph construction.
func ListOpenFlareOFCThreeHopWindow(ctx context.Context, node *model.OpenFlareNode, since time.Time, radius int) ([]model.OpenFlareNode, error) {
	return listOpenFlareOFCWindow(ctx, node, since, radius, ofcGraphColumns)
}

// ListOpenFlareOFCProbeWindow includes each candidate and its own candidate window.
func ListOpenFlareOFCProbeWindow(ctx context.Context, node *model.OpenFlareNode, since time.Time, candidateRadius int) ([]model.OpenFlareNode, error) {
	const maxCandidateHops = 2
	return listOpenFlareOFCWindow(ctx, node, since, maxCandidateHops*candidateRadius,
		ofcEndpointColumns+", capabilities_json")
}

func listOpenFlareOFCWindow(ctx context.Context, node *model.OpenFlareNode, since time.Time, perSide int, columns string) ([]model.OpenFlareNode, error) {
	if node == nil || node.OwnerUserID == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	query := liveOFCMembers(conn, node.OFCScope(), since).Select(columns)
	var lower, upper []model.OpenFlareNode
	if err := query.Session(&gorm.Session{}).Where("node_id < ?", node.NodeID).Order("node_id DESC").Limit(perSide).Find(&lower).Error; err != nil {
		return nil, err
	}
	if err := query.Session(&gorm.Session{}).Where("node_id > ?", node.NodeID).Order("node_id ASC").Limit(perSide).Find(&upper).Error; err != nil {
		return nil, err
	}
	return append(lower, upper...), nil
}

// ListOpenFlareOFCFillCandidates returns the same bounded live candidate list for each member.
func ListOpenFlareOFCFillCandidates(ctx context.Context, scope model.OFCScope, since time.Time) ([]model.OpenFlareNode, error) {
	if scope.OwnerUserID == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var nodes []model.OpenFlareNode
	query := liveOFCMembers(conn, scope, since).Select("node_id", "ip")
	const maxFillCandidates = 16 // Edge OFC peer protocol limit.
	err := query.Order("node_id ASC").Limit(maxFillCandidates).Find(&nodes).Error
	return nodes, err
}

func liveOFCMembers(conn *gorm.DB, scope model.OFCScope, since time.Time) *gorm.DB {
	if scope.OwnerUserID == 0 {
		return conn.Model(&model.OpenFlareNode{}).Where("1 = 0")
	}
	return conn.Model(&model.OpenFlareNode{}).
		Where("owner_user_id = ? AND ofc_peer_port > 0 AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL", scope.OwnerUserID).
		Where("last_seen_at >= ?", since)
}

// GetOpenFlareNodeByID returns a node by primary key.
func GetOpenFlareNodeByID(ctx context.Context, id uint) (*model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var node model.OpenFlareNode
	if err := conn.First(&node, id).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// GetOpenFlareNodeByNodeID returns a node by node_id.
func GetOpenFlareNodeByNodeID(ctx context.Context, nodeID string) (*model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var node model.OpenFlareNode
	if err := conn.Where("node_id = ?", nodeID).First(&node).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// GetOpenFlareNodeByAccessToken returns a node by access token.
func GetOpenFlareNodeByAccessToken(ctx context.Context, token string) (*model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var node model.OpenFlareNode
	if err := conn.Where("access_token = ?", token).First(&node).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// CreateOpenFlareNode inserts a new node.
func CreateOpenFlareNode(ctx context.Context, node *model.OpenFlareNode) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Create(node).Error
}

// CreateOpenFlareNodeWithTags persists the identity and its initial bindings together.
func CreateOpenFlareNodeWithTags(ctx context.Context, node *model.OpenFlareNode, tags []NodeTagBindingSpec) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return WithTunnelPortLock(func() error {
		return conn.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(node).Error; err != nil {
				return err
			}
			if tags != nil {
				if err := replaceOpenFlareNodeTagBindings(tx, node, tags); err != nil {
					return err
				}
			}
			return initializeTunnelIngress(tx, node)
		})
	})
}

// SaveOpenFlareNode persists node changes.
func SaveOpenFlareNode(ctx context.Context, node *model.OpenFlareNode) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Save(node).Error
}

// UpdateOpenFlareNodeFields updates selected columns for a node.
func UpdateOpenFlareNodeFields(ctx context.Context, node *model.OpenFlareNode, fields ...string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	if len(fields) == 0 {
		return conn.Save(node).Error
	}
	return conn.Model(node).Select(fields).Updates(node).Error
}

// UpdateOpenFlareNodeWithTags serializes updates to the node and its bindings.
func UpdateOpenFlareNodeWithTags(ctx context.Context, node *model.OpenFlareNode, tags []NodeTagBindingSpec, fields ...string) error {
	if tags == nil {
		return UpdateOpenFlareNodeFields(ctx, node, fields...)
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(node).Select(fields).Updates(node)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return replaceOpenFlareNodeTagBindings(tx, node, tags)
	})
}

// AcknowledgeOpenFlareEdgeUpdate clears only the update the running Edge confirmed.
func AcknowledgeOpenFlareEdgeUpdate(ctx context.Context, node *model.OpenFlareNode) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Model(node).
		Where("engine = ? AND access_token = ? AND update_requested = ? AND update_tag = ?", node.Engine, node.AccessToken, true, node.UpdateTag).
		Updates(map[string]any{"update_requested": false, "update_tag": "", "update_channel": "stable"}).Error
}

// UpdateOpenFlareNodeColumns updates node columns from a map of column values.
// Empty maps are no-ops.
func UpdateOpenFlareNodeColumns(ctx context.Context, node *model.OpenFlareNode, changes map[string]any) error {
	if node == nil || len(changes) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Model(node).Updates(changes).Error
}

// UpdateOpenFlareNodeRuntime updates an authenticated report and returns the state it replaced.
func UpdateOpenFlareNodeRuntime(ctx context.Context, node, previous *model.OpenFlareNode, changes map[string]any) (*model.OpenFlareNode, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	changes["status"] = node.Status
	changes["openresty_status"] = node.OpenrestyStatus
	query := conn.Model(&model.OpenFlareNode{}).
		Where("id = ? AND engine = ? AND access_token = ?", node.ID, previous.Engine, node.AccessToken)
	return updateOpenFlareNodeRuntime(query, previous, changes)
}

func updateOpenFlareNodeRuntime(query *gorm.DB, previous *model.OpenFlareNode, changes map[string]any) (*model.OpenFlareNode, error) {
	for {
		if previous == nil {
			previous = new(model.OpenFlareNode)
			if err := query.Session(&gorm.Session{}).
				Select("node_id", "name", "node_type", "status", "openresty_status", "last_seen_at", "quarantined_at").
				Take(previous).Error; err != nil {
				return nil, err
			}
		}
		result := query.Session(&gorm.Session{}).
			Where("status = ? AND openresty_status = ?", previous.Status, previous.OpenrestyStatus).
			Updates(changes)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 0 {
			return previous, nil
		}
		previous = nil
	}
}

// MarkExpiredOpenFlareNodesOffline claims newly expired nodes before notifying subscribers.
func MarkExpiredOpenFlareNodesOffline(ctx context.Context, now time.Time) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var nodes []model.OpenFlareNode
	err := conn.Model(&nodes).Clauses(clause.Returning{Columns: []clause.Column{
		{Name: "node_id"}, {Name: "name"}, {Name: "node_type"},
	}}).
		Where("status = ? AND (quarantined_at IS NULL OR quarantined_at = ?)", openFlareNodeStatusOnline, time.Time{}).
		Where("last_seen_at < ? AND last_seen_at <> ?", now.Add(-model.OpenFlareNodeHeartbeatTimeout), time.Time{}).
		UpdateColumn("status", "offline").Error
	return nodes, err
}

// UpdateOpenFlareNodeFromApplyResult updates node status, last_seen, version and last_error after an apply report.
// When applyResult is "success", current_version is set and last_error is cleared; otherwise last_error is set to message.
func UpdateOpenFlareNodeFromApplyResult(ctx context.Context, nodeID, applyResult, version, message string, now time.Time) (*model.OpenFlareNode, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	return updateOpenFlareNodeFromApplyResultTx(conn, nodeID, applyResult, version, message, now)
}

func updateOpenFlareNodeFromApplyResultTx(tx *gorm.DB, nodeID, applyResult, version, message string, now time.Time) (*model.OpenFlareNode, error) {
	query := tx.Model(&model.OpenFlareNode{}).Where("node_id = ?", nodeID)
	changes := map[string]any{"status": openFlareNodeStatusOnline, colLastSeenAt: now, "last_error": message}
	if applyResult == openFlareApplyResultSuccess {
		changes["current_version"] = version
		changes["last_error"] = ""
	}
	return updateOpenFlareNodeRuntime(query, nil, changes)
}

// DeleteOpenFlareNode removes a node by primary key.
func DeleteOpenFlareNode(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Delete(&model.OpenFlareNode{}, id).Error
}
