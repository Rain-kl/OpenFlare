// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"cmp"
	"errors"
	"slices"
	"strings"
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
		minEdgeSeen := now.Add(-60 * time.Second)
		query = query.Where(`(
			compute_direct_url <> '' OR
			compute_advertised_direct_url <> '' OR
			EXISTS (SELECT 1 FROM of_compute_relay_attachments AS a WHERE a.compute_node_id = of_nodes.id AND a.lease_expires_at > ?) OR
			(compute_invoke_socket <> '' AND host_fingerprint <> '' AND EXISTS (
				SELECT 1 FROM of_nodes AS e
				WHERE e.host_fingerprint = of_nodes.host_fingerprint
					AND e.id <> of_nodes.id
					AND e.node_type <> ?
					AND e.quarantined_at IS NULL
					AND e.last_seen_at >= ?
			)) OR
			EXISTS (SELECT 1 FROM of_compute_path_observations AS o WHERE o.compute_node_id = of_nodes.id AND o.diagnostic_code = ?)
		)`, now, model.OpenFlareComputeNodeType, minEdgeSeen, model.ComputeDiagnosticOK)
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
	direct := node.ComputeConnectionMode.AllowsPath(model.ComputePathKindDirect) &&
		node.EffectiveComputeDirectURL() != "" && node.HasCapability(protocol.ComputeDirectCapability)
	if policy.ReplicaCount() > 1 && node.NodeType != model.OpenFlareComputeNodeType && !direct {
		return false, nil
	}
	if node.NodeType == model.OpenFlareComputeNodeType && !direct {
		reachable, err := computeNodeHasReachablePath(tx, &node, now)
		if err != nil {
			return false, err
		}
		if !reachable {
			return false, nil
		}
	}
	return computeSlotAvailable(tx, deployment.ID, nodeID, capacity, now)
}

func computeNodeHasReachablePath(tx *gorm.DB, node *model.OpenFlareNode, now time.Time) (bool, error) {
	if node.ComputeConnectionMode == model.ComputePathKindRelay {
		var count int64
		err := tx.Table("of_compute_relay_attachments AS a").
			Joins(computeRelayGatewayJoin).
			Where("a.compute_node_id = ? AND r.pool_id = ?", node.ID, node.ComputeRelayPoolID).
			Where(availableComputeGateway, now).Count(&count).Error
		return count > 0, err
	}
	if !node.ComputeConnectionMode.AllowsPath(model.ComputePathKindLocalUnix) || node.ComputeInvokeSocket == "" || node.HostFingerprint == "" {
		return false, nil
	}
	var colocatedCount int64
	err := tx.Model(&model.OpenFlareNode{}).
		Where("host_fingerprint = ? AND id <> ? AND node_type <> ? AND quarantined_at IS NULL AND last_seen_at >= ?",
			node.HostFingerprint, node.ID, model.OpenFlareComputeNodeType, now.Add(-60*time.Second)).
		Count(&colocatedCount).Error
	return colocatedCount > 0, err
}

// A bound site needs at least one ready replica with a live ingress path.
func ensureComputeIngress(tx *gorm.DB, projectID uint, ready []uint, now time.Time) error {
	var bindings int64
	if err := tx.Model(&model.ProxyRoute{}).
		Where("compute_project_id = ? AND upstream_type = ? AND enabled = ?", projectID, "compute", true).
		Count(&bindings).Error; err != nil || bindings == 0 {
		return err
	}

	var edges []model.OpenFlareNode
	if err := tx.Select("id", "host_fingerprint", "capabilities_json").
		Where("node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL AND last_seen_at >= ?", now.Add(-time.Minute)).
		Find(&edges).Error; err != nil {
		return err
	}
	if len(edges) == 0 {
		return ErrComputeNotReady
	}

	var nodes []model.OpenFlareNode
	if err := tx.Where("id IN ?", ready).Find(&nodes).Error; err != nil {
		return err
	}
	edgeIDs := make([]uint, 0, len(edges))
	edgeHosts := make(map[string]bool, len(edges))
	for _, edge := range edges {
		edgeIDs = append(edgeIDs, edge.ID)
		edgeHosts[strings.TrimSpace(edge.HostFingerprint)] = true
		if slices.Contains(ready, edge.ID) && edge.HasCapability(protocol.ComputeExecutorCapability) {
			return nil
		}
	}
	delete(edgeHosts, "")
	for _, node := range nodes {
		if !node.HasCapability(protocol.ComputeExecutorCapability) {
			continue
		}
		if node.ComputeConnectionMode.AllowsPath(model.ComputePathKindLocalUnix) &&
			edgeHosts[strings.TrimSpace(node.HostFingerprint)] && strings.TrimSpace(node.ComputeInvokeSocket) != "" {
			return nil
		}
		direct := node.ComputeConnectionMode.AllowsPath(model.ComputePathKindDirect) && node.HasCapability(protocol.ComputeDirectCapability)
		if direct {
			_, err := protocol.ParseComputeEndpoint(node.EffectiveComputeDirectURL())
			direct = err == nil
		}
		relay := node.ComputeConnectionMode.AllowsPath(model.ComputePathKindRelay)
		if !direct && !relay {
			continue
		}
		reachable, err := observedComputeIngress(tx, node.ID, edgeIDs, now, direct, relay)
		if err != nil || reachable {
			return err
		}
	}
	return ErrComputeNotReady
}

func observedComputeIngress(tx *gorm.DB, nodeID uint, edges []uint, now time.Time, direct, relay bool) (bool, error) {
	paths := tx.Where("1 = 0")
	if direct {
		paths = paths.Or("o.path_kind = ?", model.ComputePathKindDirect)
	}
	if relay {
		attachments := tx.Table("of_compute_relay_attachments AS a").Select("a.relay_id").
			Joins(computeRelayGatewayJoin).
			Joins("JOIN of_nodes AS n ON n.id = a.compute_node_id").
			Where("a.compute_node_id = ? AND a.relay_verified = ? AND n.compute_relay_pool_id = r.pool_id", nodeID, true).
			Where(availableComputeGateway, now)
		paths = paths.Or("o.path_kind = ? AND o.relay_id IN (?)", model.ComputePathKindRelay, attachments)
	}
	var count int64
	err := tx.Table("of_compute_path_observations AS o").
		Where("o.compute_node_id = ? AND o.edge_node_id IN ? AND o.diagnostic_code = ? AND o.observed_at >= ?",
			nodeID, edges, model.ComputeDiagnosticOK, now.Add(-model.ComputeObservationFreshWindow)).
		Where(paths).Count(&count).Error
	return count != 0, err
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
