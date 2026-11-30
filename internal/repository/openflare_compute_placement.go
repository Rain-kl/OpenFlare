// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package repository

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type computePlacementCandidate struct {
	nodeID uint
	memory uint64
}

func reserveComputeExecutor(tx *gorm.DB, deployment *model.ComputeDeployment) error {
	if deployment.Placement == nil {
		return computeExecutorExists(tx, deployment.ExecutorNodeID)
	}
	candidates, err := matchingComputeExecutors(tx, deployment)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		reserved, err := reserveComputeCandidate(tx, deployment, candidate.nodeID)
		if err != nil || reserved {
			return err
		}
	}
	return ErrComputeCapacityUnavailable
}

func matchingComputeExecutors(tx *gorm.DB, deployment *model.ComputeDeployment) ([]computePlacementCandidate, error) {
	policy, now := deployment.Placement, time.Now().UTC()
	query := tx.Model(&model.OpenFlareNode{}).Select("id", "engine", "node_type", "compute_capacity_at", "compute_capacity_json").
		Where("node_type = ? AND engine = 'pingora' AND quarantined_at IS NULL AND compute_capacity_at >= ?", policy.NodeType, now.Add(-model.ComputeCapacityMaxAge))
	if policy.NetworkGroup != "" {
		query = query.Where("network_group = ?", policy.NetworkGroup)
	}
	if policy.NodeType == model.OpenFlareComputeNodeType {
		query = query.Where(`EXISTS (SELECT 1 FROM of_tunnels AS t
			WHERE t.compute_node_id = of_nodes.id AND t.enabled = ? AND t.quarantined_at IS NULL)`, true)
	}
	var nodes []model.OpenFlareNode
	if err := query.Find(&nodes).Error; err != nil {
		return nil, err
	}
	candidates := make([]computePlacementCandidate, 0, len(nodes))
	for _, node := range nodes {
		capacity := node.CurrentComputeCapacity(now)
		if policy.Matches(capacity, deployment.Runtime) {
			candidates = append(candidates, computePlacementCandidate{nodeID: node.ID, memory: capacity.MemoryAvailableBytes})
		}
	}
	slices.SortFunc(candidates, func(a, b computePlacementCandidate) int {
		if order := cmp.Compare(b.memory, a.memory); order != 0 {
			return order
		}
		return cmp.Compare(a.nodeID, b.nodeID)
	})
	return candidates, nil
}

func reserveComputeCandidate(tx *gorm.DB, deployment *model.ComputeDeployment, nodeID uint) (bool, error) {
	var node model.OpenFlareNode
	err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate, Options: "SKIP LOCKED"}).First(&node, nodeID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	policy := deployment.Placement
	capacity := node.CurrentComputeCapacity(time.Now().UTC())
	if node.NodeType != policy.NodeType || !node.HasCapability(protocol.ComputeExecutorCapability) ||
		(policy.NetworkGroup != "" && node.NetworkGroup != policy.NetworkGroup) ||
		!policy.Matches(capacity, deployment.Runtime) {
		return false, nil
	}
	var assigned int64
	if err := tx.Table("of_compute_deployments AS d").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id AND d.id IN (p.active_deployment_id, p.pending_deployment_id)").
		Where("d.executor_node_id = ? AND d.id <> ?", nodeID, deployment.ID).Count(&assigned).Error; err != nil {
		return false, err
	}
	if assigned >= int64(capacity.DeploymentSlots) {
		return false, nil
	}
	deployment.ExecutorNodeID = nodeID
	return true, tx.Model(deployment).Update("executor_node_id", nodeID).Error
}
