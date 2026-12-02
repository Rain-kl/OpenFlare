// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"cmp"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type computePlacementCandidate struct {
	nodeID       uint
	memory       uint64
	networkGroup string
}

const computePreparationTTL = 2 * time.Minute

func reserveComputeExecutors(tx *gorm.DB, ownerID uint64, deployment *model.ComputeDeployment, now time.Time) ([]uint, error) {
	if deployment.Placement == nil {
		return []uint{deployment.ExecutorNodeID}, reserveFixedComputeExecutor(tx, ownerID, deployment)
	}
	candidates, err := matchingComputeExecutors(tx, ownerID, deployment, now)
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
		reserved, err := reserveComputeCandidate(tx, ownerID, deployment, candidate.nodeID)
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

// Reconcile a conditional placement without resetting healthy assignments or the release pointer.
func restoreComputeReplicas(tx *gorm.DB, project *model.ComputeProject, deployment *model.ComputeDeployment, now time.Time) error {
	policy := deployment.Placement
	if policy == nil || len(policy.ExecutorNodeIDs) > 0 {
		// Fixed assignments already retry on the same executor.
		return ErrComputeCapacityUnavailable
	}
	var existing []struct {
		model.ComputePreparation
		CapabilitiesJSON string
		NodeType         string
	}
	if err := tx.Table("of_compute_replicas AS r").Select("r.*, n.capabilities_json, n.node_type").
		Joins("LEFT JOIN of_nodes AS n ON n.id = r.executor_node_id AND n.owner_user_id = ? AND n.engine = 'pingora' AND n.quarantined_at IS NULL", project.OwnerUserID).
		Where("r.deployment_id = ?", deployment.ID).Order("r.executor_node_id").Scan(&existing).Error; err != nil {
		return err
	}
	existingNodes := make(map[uint]bool, len(existing))
	var unavailable []uint
	healthy := 0
	for _, replica := range existing {
		existingNodes[replica.ExecutorNodeID] = true
		node := model.OpenFlareNode{CapabilitiesJSON: replica.CapabilitiesJSON}
		if replica.NodeType == policy.NodeType && node.HasCapability(protocol.ComputeExecutorCapability) &&
			((replica.ReadyUntil != nil && replica.ReadyUntil.After(now)) ||
				(replica.ReservedUntil != nil && replica.ReservedUntil.After(now))) {
			healthy++
		} else {
			unavailable = append(unavailable, replica.ExecutorNodeID)
		}
	}
	needed := policy.ReplicaCount() - healthy
	if needed <= 0 {
		return nil
	}
	candidates, err := matchingComputeExecutors(tx, project.OwnerUserID, deployment, now)
	if err != nil {
		return err
	}
	expires := now.Add(computePreparationTTL)
	var replacements []model.ComputePreparation
	for _, candidate := range candidates {
		if existingNodes[candidate.nodeID] {
			continue
		}
		ok, err := reserveComputeCandidate(tx, project.OwnerUserID, deployment, candidate.nodeID)
		if err != nil {
			return err
		}
		if ok {
			replacements = append(replacements, model.ComputePreparation{DeploymentID: deployment.ID,
				ExecutorNodeID: candidate.nodeID, Revision: project.IntentRevision + 1, ReservedUntil: &expires})
			if len(replacements) == needed {
				break
			}
		}
	}
	if len(replacements) == 0 {
		return ErrComputeCapacityUnavailable
	}
	return replaceComputeReplicas(tx, project, deployment, unavailable, replacements)
}

func replaceComputeReplicas(tx *gorm.DB, project *model.ComputeProject, deployment *model.ComputeDeployment, unavailable []uint, replacements []model.ComputePreparation) error {
	// Remove at most as many stale assignments as can be replaced.
	removed := unavailable[:min(len(unavailable), len(replacements))]
	if len(removed) > 0 {
		if err := tx.Where("deployment_id = ? AND executor_node_id IN ?", deployment.ID, removed).
			Delete(&model.ComputePreparation{}).Error; err != nil {
			return err
		}
	}
	if err := tx.Create(&replacements).Error; err != nil {
		return err
	}
	if slices.Contains(removed, deployment.ExecutorNodeID) {
		if err := tx.Model(deployment).UpdateColumn("executor_node_id", replacements[0].ExecutorNodeID).Error; err != nil {
			return err
		}
	}
	project.IntentRevision++
	return tx.Select("intent_revision", "updated_at").Updates(project).Error
}

func matchingComputeExecutors(tx *gorm.DB, ownerID uint64, deployment *model.ComputeDeployment, now time.Time) ([]computePlacementCandidate, error) {
	policy := deployment.Placement
	if len(policy.ExecutorNodeIDs) != 0 {
		candidates := make([]computePlacementCandidate, 0, len(policy.ExecutorNodeIDs))
		for _, id := range policy.ExecutorNodeIDs {
			candidates = append(candidates, computePlacementCandidate{nodeID: id})
		}
		return candidates, nil
	}
	query := tx.Model(&model.OpenFlareNode{}).Select("id", "engine", "node_type", "network_group", "compute_capacity_at", "compute_capacity_json").
		Where("owner_user_id = ? AND node_type = ? AND engine = 'pingora' AND quarantined_at IS NULL AND compute_capacity_at >= ?", ownerID, policy.NodeType, now.Add(-model.ComputeCapacityMaxAge))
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
					AND e.owner_user_id = of_nodes.owner_user_id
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

func reserveComputeCandidate(tx *gorm.DB, ownerID uint64, deployment *model.ComputeDeployment, nodeID uint) (bool, error) {
	var node model.OpenFlareNode
	err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate, Options: "SKIP LOCKED"}).
		Where("owner_user_id = ?", ownerID).First(&node, nodeID).Error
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
		Where("owner_user_id = ? AND host_fingerprint = ? AND id <> ? AND node_type <> ? AND quarantined_at IS NULL AND last_seen_at >= ?",
			node.OwnerUserID, node.HostFingerprint, node.ID, model.OpenFlareComputeNodeType, now.Add(-60*time.Second)).
		Count(&colocatedCount).Error
	return colocatedCount > 0, err
}

// Bound Compute sites are distributed to every Pingora Edge. Each live
// ingress must have a path to a ready replica before the pointer moves.
func ensureComputeIngress(tx *gorm.DB, project *model.ComputeProject, ready []uint, now time.Time) error {
	var bindings int64
	if err := tx.Model(&model.ProxyRoute{}).
		Where("compute_project_id = ? AND upstream_type = ? AND enabled = ?", project.ID, "compute", true).
		Count(&bindings).Error; err != nil || bindings == 0 {
		return err
	}
	var edgeIDs []uint
	if err := tx.Model(&model.OpenFlareNode{}).
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL AND last_seen_at >= ?", project.OwnerUserID, now.Add(-time.Minute)).
		Pluck("id", &edgeIDs).Error; err != nil {
		return err
	}
	if len(edgeIDs) == 0 {
		return ErrComputeNotReady
	}
	var nodes []model.OpenFlareNode
	if err := tx.Where("id IN ?", ready).Find(&nodes).Error; err != nil {
		return err
	}
	missing := make(map[uint]bool, len(edgeIDs))
	for _, edgeID := range edgeIDs {
		missing[edgeID] = true
	}
	for _, node := range nodes {
		if !node.HasCapability(protocol.ComputeExecutorCapability) {
			continue
		}
		// For an embedded executor the readiness lease already proves local residency.
		delete(missing, node.ID)
		observed, err := observedComputeIngress(tx, &node, edgeIDs, now)
		if err != nil {
			return err
		}
		for _, id := range observed {
			delete(missing, id)
		}
		if len(missing) == 0 {
			return nil
		}
	}
	return ErrComputeNotReady
}

func observedComputeIngress(tx *gorm.DB, node *model.OpenFlareNode, edges []uint, now time.Time) ([]uint, error) {
	paths := tx.Where("1 = 0")
	if node.ComputeConnectionMode.AllowsPath(model.ComputePathKindLocalUnix) &&
		filepath.IsAbs(strings.TrimSpace(node.ComputeInvokeSocket)) && strings.TrimSpace(node.HostFingerprint) != "" {
		hostEdges := tx.Model(&model.OpenFlareNode{}).Select("id").Where("host_fingerprint = ?", node.HostFingerprint)
		paths = paths.Or("o.path_kind = ? AND o.edge_node_id IN (?)", model.ComputePathKindLocalUnix, hostEdges)
	}
	if node.ComputeConnectionMode.AllowsPath(model.ComputePathKindDirect) && node.HasCapability(protocol.ComputeDirectCapability) {
		if _, err := protocol.ParseComputeEndpoint(node.EffectiveComputeDirectURL()); err == nil {
			paths = paths.Or("o.path_kind = ?", model.ComputePathKindDirect)
		}
	}
	if node.ComputeConnectionMode.AllowsPath(model.ComputePathKindRelay) {
		attachments := tx.Table("of_compute_relay_attachments AS a").Select("a.relay_id").
			Joins(computeRelayGatewayJoin).
			Where("a.compute_node_id = ? AND a.relay_verified = ? AND r.pool_id = ?", node.ID, true, node.ComputeRelayPoolID).
			Where(availableComputeGateway, now).
			Where("a.observed_at IS NULL OR a.observed_at >= ?", now.Add(-time.Minute))
		paths = paths.Or("o.path_kind = ? AND o.relay_id IN (?)", model.ComputePathKindRelay, attachments)
	}
	var observed []uint
	err := tx.Table("of_compute_path_observations AS o").
		Where("o.compute_node_id = ? AND o.edge_node_id IN ? AND o.diagnostic_code = ? AND o.observed_at >= ?",
			node.ID, edges, model.ComputeDiagnosticOK, now.Add(-model.ComputeObservationFreshWindow)).
		Where(paths).Distinct().Pluck("o.edge_node_id", &observed).Error
	return observed, err
}

func reserveFixedComputeExecutor(tx *gorm.DB, ownerID uint64, deployment *model.ComputeDeployment) error {
	var node model.OpenFlareNode
	if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("owner_user_id = ? AND node_type IN ('edge_node', ?) AND engine = 'pingora' AND quarantined_at IS NULL", ownerID, model.OpenFlareComputeNodeType).
		First(&node, deployment.ExecutorNodeID).Error; err != nil {
		return err
	}
	if !node.HasCapability(protocol.ComputeExecutorCapability) {
		return ErrComputeCapacityUnavailable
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
		Where("(p.active_deployment_id = r.deployment_id OR d.draining_until > ? OR (p.pending_deployment_id = r.deployment_id AND "+computeReservationAvailable+"))", now, now).
		Count(&assigned).Error
	return assigned < int64(capacity.DeploymentSlots), err
}
