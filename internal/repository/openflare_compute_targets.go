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

const computeTargetedAtColumn = "last_targeted_at"

// LockComputeRegionForRouteTx validates a site route against its application's region catalog.
func LockComputeRegionForRouteTx(tx *gorm.DB, projectID, regionID uint) error {
	var project model.ComputeProject
	if err := tx.Select("owner_user_id").First(&project, projectID).Error; err != nil {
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
	if err := conn.Where("project_id IN ?", ids).Order("region_id").Find(&targets).Error; err != nil {
		return err
	}
	for _, target := range targets {
		project := byID[target.ProjectID]
		project.Targets = append(project.Targets, target)
	}
	return nil
}

// DeployComputeTarget records the desired package for a region. Replica leases publish independently.
func DeployComputeTarget(ctx context.Context, ownerID uint64, projectID, deploymentID, regionID uint, revision uint64) (model.ComputeProject, error) {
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
		var target model.ComputeTarget
		err := tx.Where("project_id = ? AND region_id = ?", projectID, regionID).Take(&target).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if target.DeploymentID == deploymentID {
			return tx.Where("project_id = ?", projectID).Order("region_id").Find(&project.Targets).Error
		}
		if project.IntentRevision != revision {
			return ErrComputeIntentChanged
		}
		project.IntentRevision++
		now := time.Now().UTC()
		previous := target.DeploymentID
		if previous == 0 && regionID == 0 && project.ActiveDeploymentID != nil {
			previous = *project.ActiveDeploymentID
		}
		if err := tx.Model(&model.ComputeDeployment{}).Where("project_id = ? AND id IN ?", projectID, []uint{previous, deploymentID}).
			UpdateColumn(computeTargetedAtColumn, now).Error; err != nil {
			return err
		}
		target = model.ComputeTarget{ProjectID: projectID, RegionID: regionID, DeploymentID: deploymentID, Revision: project.IntentRevision}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&target).Error; err != nil {
			return err
		}
		project.PendingDeploymentID = nil
		if err := tx.Select("intent_revision", "pending_deployment_id", "updated_at").Updates(&project).Error; err != nil {
			return err
		}
		return tx.Where("project_id = ?", projectID).Order("region_id").Find(&project.Targets).Error
	})
	return project, err
}

const obsoleteComputePackages = `d.upload_id > 0 AND d.last_targeted_at < ?
	AND (p.active_deployment_id IS NULL OR p.active_deployment_id <> d.id OR EXISTS (
		SELECT 1 FROM of_compute_targets AS target WHERE target.project_id = p.id AND target.region_id = 0))
	AND (p.pending_deployment_id IS NULL OR p.pending_deployment_id <> d.id)
	AND (d.draining_until IS NULL OR d.draining_until <= ?)
	AND NOT EXISTS (SELECT 1 FROM of_compute_targets AS target WHERE target.deployment_id = d.id)
	AND NOT EXISTS (SELECT 1 FROM of_compute_replicas AS r WHERE r.deployment_id = d.id AND (
		r.retire_at > ? OR (r.retire_at IS NULL AND r.ready_until > ?
		AND (r.serving OR (r.region_id IS NULL AND p.active_deployment_id = d.id)))))`

// ListObsoleteComputePackages finds targeted packages whose deployment and invocation leases have drained.
func ListObsoleteComputePackages(ctx context.Context, now, cutoff time.Time, after uint, limit int) ([]model.ComputeDeployment, error) {
	var items []model.ComputeDeployment
	err := db.DB(db.WithPrimaryReads(ctx)).Table("of_compute_deployments AS d").Select("d.id, d.project_id").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Where("d.id > ?", after).Where(obsoleteComputePackages, cutoff, now, now, cutoff).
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
		Where(obsoleteComputePackages, cutoff, now, now, cutoff).Scan(&uploadID).Error
	if err != nil || uploadID == 0 {
		return 0, err
	}
	if pointsToDeployment(project.ActiveDeploymentID, deploymentID) {
		if err := tx.Model(&project).UpdateColumn("active_deployment_id", nil).Error; err != nil {
			return 0, err
		}
	}
	err = tx.Model(&model.ComputeDeployment{}).Where("id = ?", deploymentID).UpdateColumn("upload_id", 0).Error
	return uploadID, err
}

// ReconcileComputeTargets assigns an executor the current targets for its region.
// The node acquires each target on heartbeat, including after joining or coming back online.
func ReconcileComputeTargets(ctx context.Context, node *model.OpenFlareNode) error {
	if node.NodeType != model.OpenFlareComputeNodeType || node.OwnerUserID == 0 {
		return nil
	}
	var targets []model.ComputeTarget
	err := db.DB(db.WithPrimaryReads(ctx)).Table("of_compute_targets AS target").Select("target.*").
		Joins("JOIN of_compute_projects AS p ON p.id = target.project_id").
		Joins("JOIN of_nodes AS n ON n.id = ? AND n.owner_user_id = p.owner_user_id", node.ID).
		Where("target.region_id = " + computeNodeRegion).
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
		var current model.ComputeTarget
		err := tx.Table("of_compute_targets AS target").Select("target.*").
			Joins("JOIN of_nodes AS n ON n.id = ? AND n.owner_user_id = ? AND n.access_token = ? AND n.quarantined_at IS NULL", node.ID, project.OwnerUserID, node.AccessToken).
			Where("target.project_id = ? AND target.region_id = "+computeNodeRegion, project.ID).Take(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && current != target) {
			return nil
		}
		if err != nil {
			return err
		}
		replica := model.ComputePreparation{DeploymentID: current.DeploymentID, ExecutorNodeID: node.ID,
			RegionID: &current.RegionID, Revision: current.Revision}
		if current.RegionID == 0 && pointsToDeployment(project.ActiveDeploymentID, current.DeploymentID) {
			// Adopting the running package preserves its claim and readiness lease.
			res := tx.Model(&model.ComputePreparation{}).
				Where("deployment_id = ? AND executor_node_id = ? AND region_id IS NULL AND retire_at IS NULL", current.DeploymentID, node.ID).
				Updates(map[string]any{"region_id": 0, computeServingColumn: true, "reserved_until": nil})
			if res.Error != nil || res.RowsAffected != 0 {
				return res.Error
			}
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "deployment_id"}, {Name: "executor_node_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"region_id", "revision", "attempt", computeReportSequenceColumn,
				computeReadyUntilColumn, "reserved_until", computeServingColumn, "retire_at"}),
			Where: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: `of_compute_replicas.region_id IS NULL
				OR of_compute_replicas.region_id <> excluded.region_id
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
		Where("serving = ? OR deployment_id IN (?)", true, tx.Model(&model.ComputeProject{}).Select("active_deployment_id").Where("id = ?", projectID)).
		Updates(map[string]any{computeServingColumn: false, "retire_at": until}).Error
}

func rejectManualComputeRelease(tx *gorm.DB, projectID uint) error {
	var count int64
	if err := tx.Model(&model.ComputeTarget{}).Where("project_id = ?", projectID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrComputeIntentChanged
	}
	return nil
}

// ListRollingComputeRouting reads regional targets and the versions that individual replicas are serving.
func ListRollingComputeRouting(ctx context.Context, ownerID uint64, now time.Time) ([]model.ComputeRelease, []ReadyComputeReplica, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, nil, errors.New(errDatabaseNotInitialized)
	}
	serving := conn.Session(&gorm.Session{}).Table("of_compute_replicas AS r").
		Select(`d.project_id, d.id AS deployment_id, r.region_id, r.serving, r.ready_until,
			n.id AS node_id, n.owner_user_id, n.node_type, `+computeNodeRegion+` AS node_region,
			n.compute_connection_mode AS connection_mode, n.host_fingerprint, n.compute_invoke_socket AS invoke_socket,
			n.compute_direct_url AS direct_url, n.compute_advertised_direct_url AS advertised_direct_url,
			n.capabilities_json AS capabilities, n.access_token AS node_token,
			n.compute_capacity_at AS load_sample_at, n.compute_capacity_json AS capacity`).
		Joins("JOIN of_compute_deployments AS d ON d.id = r.deployment_id AND d.upload_id > 0").
		Joins(`JOIN of_nodes AS n ON n.id = r.executor_node_id AND n.owner_user_id = ?
			AND n.quarantined_at IS NULL AND n.engine = 'pingora' AND n.node_type IN ('edge_node', ?)`, ownerID, model.OpenFlareComputeNodeType).
		Where("r.ready_until > ? AND r.retire_at IS NULL", now)
	var replicas []ReadyComputeReplica
	err := conn.Table("of_compute_targets AS target").
		Select(`target.project_id, target.region_id, target.deployment_id AS target_deployment_id, target.revision AS release_sequence,
			s.deployment_id, s.ready_until, s.node_id, s.node_type, s.connection_mode, s.host_fingerprint, s.invoke_socket,
			s.direct_url, s.advertised_direct_url, s.capabilities, s.node_token, s.load_sample_at, s.capacity`).
		Joins("JOIN of_compute_projects AS p ON p.id = target.project_id AND p.owner_user_id = ?", ownerID).
		Joins(`LEFT JOIN (?) AS s ON s.project_id = p.id AND s.node_region = target.region_id
			AND ((s.serving AND s.region_id = target.region_id AND s.node_type = ?) OR
			(s.region_id IS NULL AND s.deployment_id = p.active_deployment_id AND target.region_id = 0))
			AND EXISTS (SELECT 1 FROM of_proxy_routes AS site WHERE site.compute_project_id = p.id
				AND site.compute_region_id = target.region_id AND site.upstream_type = ? AND site.enabled = ?)`,
			serving, model.OpenFlareComputeNodeType, "compute", true).
		Order("target.project_id, target.region_id, s.node_id").Scan(&replicas).Error
	if err != nil {
		return nil, nil, err
	}
	releases := make([]model.ComputeRelease, 0)
	for _, row := range replicas {
		if len(releases) == 0 || releases[len(releases)-1].ProjectID != row.ProjectID || releases[len(releases)-1].RegionID != row.RegionID {
			releases = append(releases, model.ComputeRelease{ProjectID: row.ProjectID, RegionID: row.RegionID,
				DeploymentID: row.TargetDeploymentID, ReleaseSequence: row.ReleaseSequence, Rolling: true})
		}
	}
	return releases, slices.DeleteFunc(replicas, func(row ReadyComputeReplica) bool { return row.NodeID == 0 }), nil
}
