// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"slices"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const computeRegionTags = `SELECT t.id FROM of_node_tag_bindings AS b
	JOIN of_node_tags AS t ON t.id = b.tag_id
	WHERE b.node_id = n.node_id AND t.owner_user_id = n.owner_user_id AND t.kind = 'region'`

const computeNodeRegion = `COALESCE((` + computeRegionTags + ` ORDER BY t.id LIMIT 1), 0)`

const computeNodeInTarget = `(NOT EXISTS (
	SELECT 1 FROM of_compute_target_nodes AS member WHERE member.project_id = target.project_id AND member.region_id = target.region_id
) OR EXISTS (
	SELECT 1 FROM of_compute_target_nodes AS member WHERE member.project_id = target.project_id AND member.region_id = target.region_id AND member.node_id = n.id
))`

const (
	computeTargetedAtColumn = "last_targeted_at"
	computeRetireAtColumn   = "retire_at"
	computeEdgeNodeType     = "edge_node"
)

// ErrInvalidComputeTargetNodes indicates that at least one selected executor is outside the deployment scope.
var ErrInvalidComputeTargetNodes = errors.New("invalidComputeTargetNodes")

// LockComputeRegionForRouteTx validates a site route against its application's region catalog.
func LockComputeRegionForRouteTx(tx *gorm.DB, projectID, regionID uint) error {
	var project model.ComputeProject
	if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).
		Select("owner_user_id").First(&project, projectID).Error; err != nil {
		return err
	}
	return LockNodeRegionForReferenceTx(tx, project.OwnerUserID, regionID)
}

func loadComputeTargets(conn *gorm.DB, projects []model.ComputeProject) error {
	if len(projects) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(projects))
	byID := make(map[uint]*model.ComputeProject, len(projects))
	for i := range projects {
		project := &projects[i]
		ids = append(ids, project.ID)
		byID[project.ID] = project
	}
	var targets []model.ComputeTarget
	if err := withComputeTargetNodes(conn).Where("project_id IN ?", ids).Order("region_id").Find(&targets).Error; err != nil {
		return err
	}
	for _, target := range targets {
		project := byID[target.ProjectID]
		project.Targets = append(project.Targets, target)
	}
	return nil
}

func withComputeTargetNodes(conn *gorm.DB) *gorm.DB {
	return conn.Preload("ExecutorNodes", func(query *gorm.DB) *gorm.DB { return query.Order("node_id") })
}

// DeployComputeTarget records the desired package for a region. Replica leases publish independently.
func DeployComputeTarget(ctx context.Context, ownerID uint64, projectID, deploymentID, regionID uint, revision uint64, executorIDs *[]uint) (model.ComputeProject, error) {
	var project model.ComputeProject
	err := RunInTransaction(db.WithPrimaryReads(ctx), func(tx *gorm.DB) error {
		if err := lockComputeProject(tx, projectID, &project); err != nil {
			return err
		}
		if ownerID == 0 || project.OwnerUserID != ownerID {
			return gorm.ErrRecordNotFound
		}
		if err := LockNodeRegionForReferenceTx(tx, ownerID, regionID); err != nil {
			return err
		}
		var deployment model.ComputeDeployment
		if err := tx.Where("id = ? AND project_id = ? AND upload_id > 0", deploymentID, projectID).Take(&deployment).Error; err != nil {
			return err
		}
		if err := withComputeTargetNodes(tx).Where("project_id = ?", projectID).Order("region_id").Find(&project.Targets).Error; err != nil {
			return err
		}
		var current model.ComputeTarget
		for _, target := range project.Targets {
			if target.RegionID == regionID {
				current = target
				break
			}
		}
		executors, changed := computeTargetSelection(current, executorIDs)
		if current.DeploymentID == deploymentID && !changed {
			return nil
		}
		if project.IntentRevision != revision {
			return ErrComputeIntentChanged
		}
		if executorIDs != nil && len(executors) != 0 {
			if err := validateComputeTargetNodes(tx, ownerID, regionID, executors); err != nil {
				return err
			}
		}
		if changed {
			if err := setComputeTargetNodes(tx, projectID, regionID, executors); err != nil {
				return err
			}
		}
		project.IntentRevision++
		now := time.Now().UTC()
		targetIDs := []uint{deploymentID, current.DeploymentID}
		if err := tx.Model(&model.ComputeDeployment{}).Where("project_id = ? AND id IN ?", projectID, targetIDs).
			UpdateColumn(computeTargetedAtColumn, now).Error; err != nil {
			return err
		}
		target := model.ComputeTarget{ProjectID: projectID, RegionID: regionID, DeploymentID: deploymentID, Revision: project.IntentRevision}
		if err := tx.Omit("ExecutorNodes").Clauses(clause.OnConflict{UpdateAll: true}).Create(&target).Error; err != nil {
			return err
		}
		if err := tx.Select("intent_revision", "updated_at").Updates(&project).Error; err != nil {
			return err
		}
		return withComputeTargetNodes(tx).Where("project_id = ?", projectID).Order("region_id").Find(&project.Targets).Error
	})
	return project, err
}

func computeTargetSelection(current model.ComputeTarget, requested *[]uint) ([]uint, bool) {
	if requested == nil {
		return nil, false
	}
	ids := slices.Clone(*requested)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) != len(current.ExecutorNodes) {
		return ids, true
	}
	for index, node := range current.ExecutorNodes {
		if ids[index] != node.NodeID {
			return ids, true
		}
	}
	return ids, false
}

func validateComputeTargetNodes(tx *gorm.DB, ownerID uint64, regionID uint, ids []uint) error {
	var nodes []model.OpenFlareNode
	err := tx.Table("of_nodes AS n").Select("n.id, n.engine, n.node_type, n.capabilities_json").
		Where("n.id IN ? AND n.owner_user_id = ? AND n.engine = 'pingora' AND n.quarantined_at IS NULL", ids, ownerID).
		Where(computeNodeRegion+" = ?", regionID).Find(&nodes).Error
	if err != nil {
		return err
	}
	if len(nodes) != len(ids) {
		return ErrInvalidComputeTargetNodes
	}
	for _, node := range nodes {
		if !IsComputeTargetExecutor(&node) {
			return ErrInvalidComputeTargetNodes
		}
	}
	return nil
}

// IsComputeTargetExecutor reports whether the node can be selected for a deployment, including offline instances.
func IsComputeTargetExecutor(node *model.OpenFlareNode) bool {
	return node.Engine == "pingora" && !node.IsQuarantined() &&
		(node.NodeType == model.OpenFlareComputeNodeType ||
			(node.NodeType == computeEdgeNodeType && node.HasCapability(protocol.ComputeExecutorCapability)))
}

func setComputeTargetNodes(tx *gorm.DB, projectID, regionID uint, ids []uint) error {
	if err := tx.Where("project_id = ? AND region_id = ?", projectID, regionID).Delete(&model.ComputeTargetNode{}).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	members := make([]model.ComputeTargetNode, 0, len(ids))
	for _, id := range ids {
		members = append(members, model.ComputeTargetNode{ProjectID: projectID, RegionID: regionID, NodeID: id})
	}
	if err := tx.Create(&members).Error; err != nil {
		return err
	}
	packages := tx.Model(&model.ComputeDeployment{}).Select("id").Where("project_id = ?", projectID)
	excluded := tx.Where("deployment_id IN (?) AND region_id = ? AND executor_node_id NOT IN ? AND retire_at IS NULL", packages, regionID, ids)
	now := time.Now().UTC()
	if err := excluded.Session(&gorm.Session{}).Model(&model.ComputePreparation{}).
		Where("serving = ? AND ready_until > ?", true, now).
		Updates(map[string]any{computeServingColumn: false, computeRetireAtColumn: now.Add(protocol.ComputeGrantTTL + 15*time.Second)}).Error; err != nil {
		return err
	}
	return excluded.Delete(&model.ComputePreparation{}).Error
}

const obsoleteComputePackages = `d.upload_id > 0 AND d.last_targeted_at < ?
	AND NOT EXISTS (SELECT 1 FROM of_compute_targets AS target WHERE target.deployment_id = d.id)
	AND NOT EXISTS (SELECT 1 FROM of_compute_replicas AS r WHERE r.deployment_id = d.id AND (
		r.retire_at > ? OR (r.retire_at IS NULL AND r.ready_until > ? AND r.serving)))`

// ListObsoleteComputePackages finds targeted packages whose deployment and invocation leases have drained.
func ListObsoleteComputePackages(ctx context.Context, now, cutoff time.Time, after uint, limit int) ([]model.ComputeDeployment, error) {
	var items []model.ComputeDeployment
	err := db.DB(db.WithPrimaryReads(ctx)).Table("of_compute_deployments AS d").Select("d.id, d.project_id").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Where("d.id > ?", after).Where(obsoleteComputePackages, cutoff, now, cutoff).
		Order("d.id").Limit(limit).Scan(&items).Error
	return items, err
}

// DetachObsoleteComputePackageTx fences redeployment and retires the storage reference while retaining its history.
func DetachObsoleteComputePackageTx(tx *gorm.DB, projectID, deploymentID uint, now, cutoff time.Time) (uint64, error) {
	var project model.ComputeProject
	if err := lockComputeProject(tx, projectID, &project); err != nil {
		return 0, err
	}
	var uploadID uint64
	err := tx.Table("of_compute_deployments AS d").Select("d.upload_id").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Where("d.id = ? AND d.project_id = ?", deploymentID, projectID).
		Where(obsoleteComputePackages, cutoff, now, cutoff).Scan(&uploadID).Error
	if err != nil || uploadID == 0 {
		return 0, err
	}
	err = tx.Model(&model.ComputeDeployment{}).Where("id = ?", deploymentID).UpdateColumn("upload_id", 0).Error
	return uploadID, err
}

// ReconcileComputeTargets assigns an executor the current targets for its region.
// The node acquires each target on heartbeat, including after joining or coming back online.
func ReconcileComputeTargets(ctx context.Context, node *model.OpenFlareNode) error {
	if node.OwnerUserID == 0 || node.Engine != "pingora" || !node.HasCapability(protocol.ComputeExecutorCapability) ||
		(node.NodeType != computeEdgeNodeType && node.NodeType != model.OpenFlareComputeNodeType) {
		return nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	now := time.Now().UTC()
	var nodeRegion uint
	if err := conn.Session(&gorm.Session{}).Table("of_nodes AS n").Select(computeNodeRegion).Where("n.id = ?", node.ID).Scan(&nodeRegion).Error; err != nil {
		return err
	}
	drainUntil := now.Add(protocol.ComputeGrantTTL + 15*time.Second)
	if err := conn.Session(&gorm.Session{}).Model(&model.ComputePreparation{}).
		Where("executor_node_id = ? AND region_id <> ? AND retire_at IS NULL AND serving = ? AND ready_until > ?",
			node.ID, nodeRegion, true, now).
		Updates(map[string]any{computeServingColumn: false, computeRetireAtColumn: drainUntil}).Error; err != nil {
		return err
	}
	if err := conn.Session(&gorm.Session{}).Where("executor_node_id = ? AND region_id <> ? AND retire_at IS NULL", node.ID, nodeRegion).
		Delete(&model.ComputePreparation{}).Error; err != nil {
		return err
	}
	var targets []model.ComputeTarget
	err := conn.Session(&gorm.Session{}).Table("of_compute_targets AS target").Select("target.*").
		Joins("JOIN of_compute_projects AS p ON p.id = target.project_id").
		Joins("JOIN of_nodes AS n ON n.id = ? AND n.owner_user_id = p.owner_user_id", node.ID).
		Where("p.stopped = ?", false).
		Where("target.region_id = ?", nodeRegion).
		Where(computeNodeInTarget).
		Where(`NOT EXISTS (SELECT 1 FROM of_compute_replicas AS r WHERE r.deployment_id = target.deployment_id
			AND r.executor_node_id = n.id AND r.region_id = target.region_id AND (r.serving OR r.revision = target.revision) AND r.retire_at IS NULL)`).
		Order("target.project_id").Find(&targets).Error
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := assignComputeTarget(ctx, node, target); err != nil {
			return err
		}
	}
	return nil
}

func assignComputeTarget(ctx context.Context, node *model.OpenFlareNode, target model.ComputeTarget) error {
	return RunInTransaction(db.WithPrimaryReads(ctx), func(tx *gorm.DB) error {
		var project model.ComputeProject
		if err := lockComputeProject(tx, target.ProjectID, &project); err != nil {
			return err
		}
		if project.Stopped {
			return nil
		}
		var current model.ComputeTarget
		err := tx.Table("of_compute_targets AS target").Select("target.*").
			Joins("JOIN of_nodes AS n ON n.id = ? AND n.owner_user_id = ? AND n.access_token = ? AND n.quarantined_at IS NULL", node.ID, project.OwnerUserID, node.AccessToken).
			Where("target.project_id = ? AND target.region_id = "+computeNodeRegion, project.ID).
			Where(computeNodeInTarget).Take(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.Revision != target.Revision {
			return nil
		}
		replica := model.ComputePreparation{
			DeploymentID: current.DeploymentID, ExecutorNodeID: node.ID,
			RegionID: current.RegionID, Revision: current.Revision,
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "deployment_id"}, {Name: "executor_node_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"region_id", "revision", "attempt", computeReportSequenceColumn,
				computeReadyUntilColumn, computeServingColumn, computeRetireAtColumn}),
			Where: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: `of_compute_replicas.region_id <> excluded.region_id
				OR (NOT of_compute_replicas.serving AND of_compute_replicas.revision <> excluded.revision)
				OR of_compute_replicas.retire_at IS NOT NULL`}}},
		}).Create(&replica).Error
	})
}

func switchComputeReplica(tx *gorm.DB, projectID, deploymentID, nodeID uint, now time.Time) error {
	// Older grants can still be in transit. Keep the package resident while they expire.
	until := now.Add(protocol.ComputeGrantTTL + 15*time.Second)
	return tx.Model(&model.ComputePreparation{}).
		Where("executor_node_id = ? AND deployment_id <> ? AND retire_at IS NULL", nodeID, deploymentID).
		Where("deployment_id IN (?)", tx.Model(&model.ComputeDeployment{}).Select("id").Where("project_id = ?", projectID)).
		Where("serving = ?", true).
		Updates(map[string]any{computeServingColumn: false, computeRetireAtColumn: until}).Error
}

// ListComputeRouting reads regional targets and the versions that individual replicas are serving.
// Non-rolling callers receive only main-region targets with replicas serving the target package.
func ListComputeRouting(ctx context.Context, ownerID uint64, now time.Time, rolling bool) ([]model.ComputeRelease, []ReadyComputeReplica, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, nil, errors.New(errDatabaseNotInitialized)
	}
	serving := conn.Session(&gorm.Session{}).Table("of_compute_replicas AS r").
		Select(`d.project_id, d.id AS deployment_id, r.region_id, r.serving, r.ready_until,
			n.id AS node_id, n.owner_user_id, n.node_type, `+computeNodeRegion+` AS node_region,
			n.host_fingerprint, n.compute_invoke_socket AS invoke_socket,
			n.capabilities_json AS capabilities, n.access_token AS node_token,
			n.compute_capacity_at AS load_sample_at, n.compute_capacity_json AS capacity`).
		Joins("JOIN of_compute_deployments AS d ON d.id = r.deployment_id AND d.upload_id > 0").
		Joins(`JOIN of_nodes AS n ON n.id = r.executor_node_id AND n.owner_user_id = ?
			AND n.quarantined_at IS NULL AND n.engine = 'pingora' AND n.node_type IN ('edge_node', ?)`, ownerID, model.OpenFlareComputeNodeType).
		Where("r.serving = ? AND r.ready_until > ? AND r.retire_at IS NULL", true, now)
	query := conn.Table("of_compute_targets AS target").
		Select(`target.project_id, target.region_id, target.deployment_id AS target_deployment_id, target.revision AS release_sequence,
			s.deployment_id, s.ready_until, s.node_id, s.node_type, s.host_fingerprint, s.invoke_socket,
			s.capabilities, s.node_token, s.load_sample_at, s.capacity`).
		Joins("JOIN of_compute_projects AS p ON p.id = target.project_id AND p.owner_user_id = ? AND p.stopped = ?", ownerID, false)
	if rolling {
		query = query.Joins(`LEFT JOIN (?) AS s ON s.project_id = p.id AND s.node_region = target.region_id
			AND s.region_id = target.region_id
			AND EXISTS (SELECT 1 FROM of_proxy_routes AS site WHERE site.compute_project_id = p.id
				AND site.compute_region_id = target.region_id AND site.upstream_type = ? AND site.enabled = ?)`,
			serving, "compute", true)
	} else {
		query = query.Where("target.region_id = 0").
			Joins(`LEFT JOIN (?) AS s ON s.project_id = p.id AND s.node_region = 0
				AND s.region_id = 0 AND s.deployment_id = target.deployment_id
				AND EXISTS (SELECT 1 FROM of_proxy_routes AS site WHERE site.compute_project_id = p.id
					AND site.compute_region_id = 0 AND site.upstream_type = ? AND site.enabled = ?)`,
				serving, "compute", true)
	}
	var replicas []ReadyComputeReplica
	if err := query.Order("target.project_id, target.region_id, s.node_id").Scan(&replicas).Error; err != nil {
		return nil, nil, err
	}
	releases := make([]model.ComputeRelease, 0)
	for _, row := range replicas {
		if len(releases) == 0 || releases[len(releases)-1].ProjectID != row.ProjectID || releases[len(releases)-1].RegionID != row.RegionID {
			releases = append(releases, model.ComputeRelease{
				ProjectID: row.ProjectID, RegionID: row.RegionID,
				DeploymentID: row.TargetDeploymentID, ReleaseSequence: row.ReleaseSequence, Rolling: rolling,
			})
		}
	}
	return releases, slices.DeleteFunc(replicas, func(row ReadyComputeReplica) bool { return row.NodeID == 0 }), nil
}

// ListComputeMeshEdges locates live Edge nodes on the requested executor hosts.
func ListComputeMeshEdges(ctx context.Context, ownerID uint64, hosts []string, since time.Time) ([]model.OpenFlareNode, error) {
	if ownerID == 0 || len(hosts) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var edges []model.OpenFlareNode
	err := conn.Select("node_id, host_fingerprint, capabilities_json").
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL AND ofc_peer_port > 0", ownerID).
		Where("host_fingerprint IN ? AND last_seen_at >= ?", hosts, since).
		Order("node_id").Find(&edges).Error
	return edges, err
}
