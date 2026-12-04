// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

const (
	eligiblePerformanceNodes = "engine = 'pingora' AND node_type = 'edge_node'"
	performancePolicyColumn  = "performance_policy_id"
)

// ErrInvalidPerformancePolicyNodes indicates that a selected node is ineligible.
var ErrInvalidPerformancePolicyNodes = errors.New("all selected nodes must be OpenFlare Edge nodes")

// PerformanceAssignment summarizes one eligible Edge's policy assignment.
type PerformanceAssignment struct {
	NodeID   string `json:"node_id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	PolicyID *uint  `json:"policy_id"`
} // @name model.PerformancePolicyNode

// ListPerformanceAssignments returns Edge assignments in display order.
func ListPerformanceAssignments(ctx context.Context) ([]PerformanceAssignment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	nodes := make([]PerformanceAssignment, 0)
	err := conn.Model(&model.OpenFlareNode{}).
		Select("node_id, name, status, performance_policy_id AS policy_id").
		Where(eligiblePerformanceNodes).Order("name, node_id").Find(&nodes).Error
	return nodes, err
}

// SetPerformanceAssignments replaces all assignments for one policy in the caller's transaction.
func SetPerformanceAssignments(ctx context.Context, policyID uint, nodeIDs []string) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		table := (model.OpenFlareNode{}).TableName()
		stale := tx.Table(table).Where("performance_policy_id = ?", policyID)
		if len(nodeIDs) > 0 {
			stale = stale.Where("node_id NOT IN ?", nodeIDs)
		}
		if err := stale.UpdateColumn(performancePolicyColumn, nil).Error; err != nil {
			return err
		}
		if len(nodeIDs) == 0 {
			return nil
		}
		result := tx.Table(table).Where(eligiblePerformanceNodes).
			Where("node_id IN ?", nodeIDs).UpdateColumn(performancePolicyColumn, policyID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(nodeIDs)) {
			return ErrInvalidPerformancePolicyNodes
		}
		return nil
	})
}

// GetPerformanceAssignment loads the selected policy ID for an eligible Edge.
func GetPerformanceAssignment(ctx context.Context, nodeID string) (*uint, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var node model.OpenFlareNode
	err := conn.Select(performancePolicyColumn).Where("node_id = ?", nodeID).
		Where(eligiblePerformanceNodes).Take(&node).Error
	return node.PerformancePolicyID, err
}
