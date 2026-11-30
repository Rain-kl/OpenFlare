// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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
	nodeID       uint
	memory       uint64
	networkGroup string
}

const computePreparationTTL = 2 * time.Minute

func reserveComputeExecutors(tx *gorm.DB, deployment *model.ComputeDeployment, now time.Time) ([]uint, error) {
	if deployment.Placement == nil {
		return []uint{deployment.ExecutorNodeID}, reserveFixedComputeExecutor(tx, deployment)
	}
	candidates, err := matchingComputeExecutors(tx, deployment, now)
	if err != nil {
		return nil, err
	}
	selected := make([]uint, 0, deployment.Placement.ReplicaCount())
	seenGroups := make(map[string]bool)
	for len(candidates) != 0 {
		index := 0
		if len(deployment.Placement.ExecutorNodeIDs) == 0 {
			if diverse := slices.IndexFunc(candidates, func(item computePlacementCandidate) bool {
				return !seenGroups[item.networkGroup]
			}); diverse >= 0 {
				index = diverse
			}
		}
		candidate := candidates[index]
		candidates = slices.Delete(candidates, index, index+1)
		reserved, err := reserveComputeCandidate(tx, deployment, candidate.nodeID)
		if err != nil {
			return nil, err
		}
		if reserved {
			selected = append(selected, candidate.nodeID)
			seenGroups[candidate.networkGroup] = true
			if len(selected) == cap(selected) {
				return selected, nil
			}
		}
	}
	return nil, ErrComputeCapacityUnavailable
}

func matchingComputeExecutors(tx *gorm.DB, deployment *model.ComputeDeployment, now time.Time) ([]computePlacementCandidate, error) {
	policy := deployment.Placement
	if len(policy.ExecutorNodeIDs) != 0 {
		candidates := make([]computePlacementCandidate, 0, len(policy.ExecutorNodeIDs))
		for _, id := range policy.ExecutorNodeIDs {
			candidates = append(candidates, computePlacementCandidate{nodeID: id})
		}
		return candidates, nil
	}
	query := tx.Model(&model.OpenFlareNode{}).Select("id", "engine", "node_type", "network_group", "compute_capacity_at", "compute_capacity_json").
		Where("node_type = ? AND engine = 'pingora' AND quarantined_at IS NULL AND compute_capacity_at >= ?", policy.NodeType, now.Add(-model.ComputeCapacityMaxAge))
	if policy.NetworkGroup != "" {
		query = query.Where("network_group = ?", policy.NetworkGroup)
	}
	if policy.ReplicaCount() > 1 && policy.NodeType != model.OpenFlareComputeNodeType {
		query = query.Where("compute_direct_url <> ''")
	}
	if policy.NodeType == model.OpenFlareComputeNodeType {
		query = query.Where(`compute_direct_url <> '' OR EXISTS (SELECT 1 FROM of_tunnels AS t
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
			candidates = append(candidates, computePlacementCandidate{nodeID: node.ID, memory: capacity.MemoryAvailableBytes, networkGroup: node.NetworkGroup})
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
	now := time.Now().UTC()
	capacity := node.CurrentComputeCapacity(now)
	if node.NodeType != policy.NodeType || !node.HasCapability(protocol.ComputeExecutorCapability) ||
		(policy.NetworkGroup != "" && node.NetworkGroup != policy.NetworkGroup) ||
		!policy.Matches(capacity, deployment.Runtime) {
		return false, nil
	}
	direct := node.ComputeDirectURL != "" && node.HasCapability(protocol.ComputeDirectCapability)
	if policy.ReplicaCount() > 1 && node.NodeType != model.OpenFlareComputeNodeType && !direct {
		return false, nil
	}
	if node.NodeType == model.OpenFlareComputeNodeType && !direct {
		var tunnel model.Tunnel
		err := tx.Select("id").Where("compute_node_id = ? AND enabled = ? AND quarantined_at IS NULL", nodeID, true).Take(&tunnel).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return computeSlotAvailable(tx, deployment.ID, nodeID, capacity, now)
}

func reserveFixedComputeExecutor(tx *gorm.DB, deployment *model.ComputeDeployment) error {
	var node model.OpenFlareNode
	if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("node_type IN ('edge_node', ?) AND engine = 'pingora' AND quarantined_at IS NULL", model.OpenFlareComputeNodeType).
		First(&node, deployment.ExecutorNodeID).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	if capacity := node.CurrentComputeCapacity(now); capacity != nil {
		available, err := computeSlotAvailable(tx, deployment.ID, node.ID, capacity, now)
		if err != nil {
			return err
		}
		if !available {
			return ErrComputeCapacityUnavailable
		}
	}
	return nil
}

func computeSlotAvailable(tx *gorm.DB, deploymentID, nodeID uint, capacity *model.ComputeCapacity, now time.Time) (bool, error) {
	var assigned int64
	err := tx.Table("of_compute_replicas AS r").
		Joins("JOIN of_compute_deployments AS d ON d.id = r.deployment_id").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Where("r.executor_node_id = ? AND r.deployment_id <> ?", nodeID, deploymentID).
		Where("(p.active_deployment_id = r.deployment_id OR (p.pending_deployment_id = r.deployment_id AND "+computeReservationAvailable+"))", now).
		Count(&assigned).Error
	return assigned < int64(capacity.DeploymentSlots), err
}
