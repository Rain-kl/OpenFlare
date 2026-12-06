// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func mapNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

func withTargetNodes(conn *gorm.DB) *gorm.DB {
	return conn.Preload("ExecutorNodes", func(query *gorm.DB) *gorm.DB {
		return query.Order("node_id")
	})
}

func loadTargets(conn *gorm.DB, projects []ProjectRow) error {
	if len(projects) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(projects))
	byID := make(map[uint]*ProjectRow, len(projects))
	for i := range projects {
		project := &projects[i]
		ids = append(ids, project.ID)
		byID[project.ID] = project
	}
	var targets []TargetRow
	if err := withTargetNodes(conn).Where("project_id IN ?", ids).Order("region_id").Find(&targets).Error; err != nil {
		return err
	}
	for _, target := range targets {
		project := byID[target.ProjectID]
		project.Targets = append(project.Targets, target)
	}
	return nil
}

// LockProject locks a compute project row for write mutation (upgrading SQLite read tx first).
func LockProject(ctx context.Context, projectID uint) (ProjectRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return ProjectRow{}, db.ErrDatabaseNotInitialized
	}
	if conn.Name() == sqliteDialect {
		// SQLite has no row lock. Take the write lock before reading an intent or target.
		if err := conn.Model(&ProjectRow{}).Where("id = ?", projectID).
			UpdateColumn("intent_revision", gorm.Expr("intent_revision")).Error; err != nil {
			return ProjectRow{}, err
		}
	}
	var project ProjectRow
	err := conn.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&project, projectID).Error
	return project, mapNotFound(err)
}

// LockProjectShare acquires a shared row lock on of_compute_projects.
func LockProjectShare(ctx context.Context, projectID uint) (ProjectRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return ProjectRow{}, db.ErrDatabaseNotInitialized
	}
	var project ProjectRow
	err := conn.Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).
		Select("id, owner_user_id").First(&project, projectID).Error
	return project, mapNotFound(err)
}

// CreateProject persists a new compute project.
func CreateProject(ctx context.Context, project *ProjectRow) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(project).Error
}

// ListProjects returns a filtered page of compute projects and their regional targets.
func ListProjects(ctx context.Context, input ProjectListFilter) ([]ProjectRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	items := make([]ProjectRow, 0)
	query := conn.Session(&gorm.Session{}).Model(&ProjectRow{})
	if search := strings.TrimSpace(input.Search); search != "" {
		query = query.Where(`LOWER(name) LIKE ? ESCAPE '\'`, "%"+util.EscapeLike(strings.ToLower(search))+"%")
	}
	const hasTargets = "EXISTS (SELECT 1 FROM of_compute_targets WHERE project_id = of_compute_projects.id)"
	switch input.Status {
	case "configured":
		query = query.Where(hasTargets).Where("stopped = ?", false)
	case "stopped":
		query = query.Where("stopped = ?", true)
	case "unpublished":
		query = query.Where("NOT "+hasTargets).Where("stopped = ?", false)
	}
	switch input.Sort {
	case "updated":
		query = query.Order("updated_at DESC")
	case "name":
		query = query.Order("LOWER(name)")
	}
	if err := computeList(query.Offset(input.Offset), input.Before, input.Limit).Find(&items).Error; err != nil {
		return nil, err
	}
	return items, loadTargets(conn, items)
}

// GetProject loads a compute project and its regional targets.
func GetProject(ctx context.Context, projectID uint) (ProjectRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return ProjectRow{}, db.ErrDatabaseNotInitialized
	}
	projects := make([]ProjectRow, 1)
	if err := conn.Session(&gorm.Session{}).First(&projects[0], projectID).Error; err != nil {
		return projects[0], mapNotFound(err)
	}
	err := loadTargets(conn, projects)
	return projects[0], err
}

// RenameProject updates a project's name inside a primary-read transaction.
func RenameProject(ctx context.Context, ownerID uint64, projectID uint, name string) (ProjectRow, error) {
	var project ProjectRow
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		var err error
		project, err = LockProject(txCtx, projectID)
		if err != nil {
			return err
		}
		if ownerID == 0 || project.OwnerUserID != ownerID {
			return ErrNotFound
		}
		conn := db.DB(txCtx)
		if project.Name != name {
			project.Name = name
			if err := conn.Select("name", "updated_at").Updates(&project).Error; err != nil {
				return err
			}
		}
		return withTargetNodes(conn).Where("project_id = ?", projectID).Order("region_id").Find(&project.Targets).Error
	})
	return project, err
}

// ListTargetsForProject loads all regional targets and their node selections for projectID.
func ListTargetsForProject(ctx context.Context, projectID uint) ([]TargetRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var targets []TargetRow
	err := withTargetNodes(conn).Where("project_id = ?", projectID).Order("region_id").Find(&targets).Error
	return targets, err
}

// HasUploadedDeployment reports whether a deployment with an active upload exists for projectID.
func HasUploadedDeployment(ctx context.Context, projectID, deploymentID uint) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	var deployment DeploymentRow
	err := conn.Where("id = ? AND project_id = ? AND upload_id > 0", deploymentID, projectID).Take(&deployment).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, ErrNotFound
	}
	return err == nil, err
}

// ReplaceTargetNodes updates explicit target executor node selections and drains deselected replicas.
func ReplaceTargetNodes(ctx context.Context, projectID, regionID uint, ids []uint, now, drainUntil time.Time) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if err := conn.Where("project_id = ? AND region_id = ?", projectID, regionID).Delete(&TargetNodeRow{}).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	members := make([]TargetNodeRow, 0, len(ids))
	for _, id := range ids {
		members = append(members, TargetNodeRow{ProjectID: projectID, RegionID: regionID, NodeID: id})
	}
	if err := conn.Create(&members).Error; err != nil {
		return err
	}
	packages := conn.Model(&DeploymentRow{}).Select("id").Where("project_id = ?", projectID)
	excluded := conn.Where("deployment_id IN (?) AND region_id = ? AND executor_node_id NOT IN ? AND retire_at IS NULL", packages, regionID, ids)
	if err := excluded.Session(&gorm.Session{}).Model(&ReplicaRow{}).
		Where("serving = ? AND ready_until > ?", true, now).
		Updates(map[string]any{colServing: false, colRetireAt: drainUntil}).Error; err != nil {
		return err
	}
	return excluded.Delete(&ReplicaRow{}).Error
}

// SaveDeployedTarget commits target deployment and bumps intent revision inside an active transaction.
func SaveDeployedTarget(ctx context.Context, project *ProjectRow, regionID, deploymentID, previousDeploymentID uint, now time.Time) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	targetIDs := []uint{deploymentID, previousDeploymentID}
	if err := conn.Model(&DeploymentRow{}).Where("project_id = ? AND id IN ?", project.ID, targetIDs).
		UpdateColumn("last_targeted_at", now).Error; err != nil {
		return err
	}
	target := TargetRow{
		ProjectID:    project.ID,
		RegionID:     regionID,
		DeploymentID: deploymentID,
		Revision:     project.IntentRevision,
	}
	if err := conn.Omit("ExecutorNodes").Clauses(clause.OnConflict{UpdateAll: true}).Create(&target).Error; err != nil {
		return err
	}
	if err := conn.Select("intent_revision", "updated_at").Updates(project).Error; err != nil {
		return err
	}
	return withTargetNodes(conn).Where("project_id = ?", project.ID).Order("region_id").Find(&project.Targets).Error
}

// ClearProjectTargets deletes all regional targets, target node constraints, and replicas for projectID.
func ClearProjectTargets(ctx context.Context, projectID uint) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	if err := conn.Where("project_id = ?", projectID).Delete(&TargetNodeRow{}).Error; err != nil {
		return false, err
	}
	targets := conn.Where("project_id = ?", projectID).Delete(&TargetRow{})
	if targets.Error != nil {
		return false, targets.Error
	}
	replicas := conn.Where("deployment_id IN (?)", conn.Model(&DeploymentRow{}).
		Select("id").Where("project_id = ?", projectID)).Delete(&ReplicaRow{})
	return targets.RowsAffected > 0 || replicas.RowsAffected > 0, replicas.Error
}

// ListDistinctProjectUploadIDs returns sorted non-zero upload IDs referenced by project deployments.
func ListDistinctProjectUploadIDs(ctx context.Context, projectID uint) ([]uint64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var uploads []uint64
	err := conn.Model(&DeploymentRow{}).Where("project_id = ? AND upload_id > 0", projectID).
		Order("upload_id").Distinct("upload_id").Pluck("upload_id", &uploads).Error
	return uploads, err
}

// DeleteProjectAndDeployments deletes all deployments and the project row inside an active transaction.
func DeleteProjectAndDeployments(ctx context.Context, project *ProjectRow) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if err := conn.Where("project_id = ?", project.ID).Delete(&DeploymentRow{}).Error; err != nil {
		return err
	}
	return conn.Delete(project).Error
}

// RevokeProject clears targets/replicas and increments intent revision.
func RevokeProject(ctx context.Context, ownerID uint64, projectID uint, revision uint64) (ProjectRow, error) {
	return updateIntent(ctx, ownerID, projectID, revision, func(txCtx context.Context, project *ProjectRow) error {
		conn := db.DB(txCtx)
		now := time.Now().UTC()
		if err := conn.Model(&DeploymentRow{}).Where("project_id = ? AND last_targeted_at IS NOT NULL", projectID).
			UpdateColumn("last_targeted_at", now).Error; err != nil {
			return err
		}
		changed, err := ClearProjectTargets(txCtx, projectID)
		if err != nil || !changed {
			return err
		}
		project.IntentRevision++
		project.Stopped = false
		return conn.Select("intent_revision", "stopped", "updated_at").Updates(project).Error
	})
}

// ChangeRuntime updates stopped state or runtime generation across all project targets.
func ChangeRuntime(ctx context.Context, ownerID uint64, projectID uint, revision uint64, action string) (ProjectRow, error) {
	return updateIntent(ctx, ownerID, projectID, revision, func(txCtx context.Context, project *ProjectRow) error {
		conn := db.DB(txCtx)
		targets := conn.Where("project_id = ?", projectID)
		if err := withTargetNodes(targets).Order("region_id").Find(&project.Targets).Error; err != nil {
			return err
		}
		if len(project.Targets) == 0 || (action == "restart" && project.Stopped) {
			return ErrRuntimeState
		}
		stopping := action == "stop"
		if action != "restart" && project.Stopped == stopping {
			return nil
		}
		project.IntentRevision++
		project.Stopped = stopping
		if !stopping {
			project.RuntimeGeneration = project.IntentRevision
		}
		if err := conn.Model(&TargetRow{}).Where("project_id = ?", projectID).
			UpdateColumn("revision", project.IntentRevision).Error; err != nil {
			return err
		}
		if err := conn.Where("deployment_id IN (?)", conn.Model(&DeploymentRow{}).Select("id").Where("project_id = ?", projectID)).
			Delete(&ReplicaRow{}).Error; err != nil {
			return err
		}
		for index := range project.Targets {
			project.Targets[index].Revision = project.IntentRevision
		}
		return conn.Select("intent_revision", "stopped", "runtime_generation", "updated_at").Updates(project).Error
	})
}

func updateIntent(ctx context.Context, ownerID uint64, projectID uint, revision uint64, update func(context.Context, *ProjectRow) error) (ProjectRow, error) {
	var project ProjectRow
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		var err error
		project, err = LockProject(txCtx, projectID)
		if err != nil {
			return err
		}
		if ownerID == 0 || project.OwnerUserID != ownerID {
			return ErrNotFound
		}
		if project.IntentRevision != revision {
			return ErrIntentChanged
		}
		return update(txCtx, &project)
	})
	return project, err
}

func computeList(query *gorm.DB, before uint, limit int) *gorm.DB {
	if before != 0 {
		query = query.Where("id < ?", before)
	}
	return query.Order("id DESC").Limit(limit)
}

// ListDeployments lists immutable deployment history and replica statuses for projectID.
func ListDeployments(ctx context.Context, projectID, before uint, limit int) ([]DeploymentViewRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	conn = conn.Session(&gorm.Session{})
	var deployments []DeploymentRow
	if err := computeList(conn.Where("project_id = ?", projectID), before, limit).Find(&deployments).Error; err != nil {
		return nil, err
	}
	return describeDeployments(conn, deployments)
}

// GetDeploymentView returns one deployment and its replica records.
func GetDeploymentView(ctx context.Context, projectID, deploymentID uint) (DeploymentViewRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return DeploymentViewRow{}, db.ErrDatabaseNotInitialized
	}
	conn = conn.Session(&gorm.Session{})
	var deployment DeploymentRow
	if err := conn.Where("project_id = ?", projectID).First(&deployment, deploymentID).Error; err != nil {
		return DeploymentViewRow{}, mapNotFound(err)
	}
	items, err := describeDeployments(conn, []DeploymentRow{deployment})
	if err != nil {
		return DeploymentViewRow{}, err
	}
	return items[0], nil
}

func describeDeployments(conn *gorm.DB, deployments []DeploymentRow) ([]DeploymentViewRow, error) {
	items := make([]DeploymentViewRow, len(deployments))
	if len(deployments) == 0 {
		return items, nil
	}
	indices := make(map[uint]int, len(deployments))
	ids := make([]uint, 0, len(deployments))
	for i, deployment := range deployments {
		items[i].DeploymentRow = deployment
		items[i].PackageRetired = deployment.UploadID == 0
		indices[deployment.ID] = i
		ids = append(ids, deployment.ID)
	}
	var replicas []ReplicaRow
	if err := conn.Where("deployment_id IN ?", ids).Order("executor_node_id").Find(&replicas).Error; err != nil {
		return nil, err
	}
	for _, replica := range replicas {
		item := &items[indices[replica.DeploymentID]]
		item.Replicas = append(item.Replicas, replica)
	}
	return items, nil
}

// CreateDeployment links an ingested upload record to a new immutable deployment inside a transaction.
func CreateDeployment(ctx context.Context, deployment *DeploymentRow, verifyUpload func(context.Context, uint64, string, int64) error) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if _, err := LockProject(txCtx, deployment.ProjectID); err != nil {
			return err
		}
		if err := verifyUpload(txCtx, deployment.UploadID, deployment.PackageSHA256, deployment.PackageSize); err != nil {
			return mapNotFound(err)
		}
		return db.DB(txCtx).Create(deployment).Error
	})
}

// HasDeploymentUpload reports whether any deployment references uploadID.
func HasDeploymentUpload(ctx context.Context, uploadID uint64) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	var count int64
	err := conn.Model(&DeploymentRow{}).Where("upload_id = ?", uploadID).Count(&count).Error
	return count != 0, err
}

// ListAssignments returns assigned or draining deployments for an authenticated executor in nodeRegion.
func ListAssignments(ctx context.Context, ownerID uint64, executorID, nodeRegion uint, now time.Time) ([]AssignmentRow, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	rows := make([]AssignmentRow, 0)
	err := assignmentQuery(conn, ownerID, executorID, nodeRegion, now).Order("d.id ASC").Find(&rows).Error
	return rows, err
}

// GetAssignment loads a single exact deployment assignment matching revision for an executor.
func GetAssignment(ctx context.Context, ownerID uint64, executorID, nodeRegion, projectID, deploymentID uint, revision uint64, now time.Time) (AssignmentRow, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return AssignmentRow{}, db.ErrDatabaseNotInitialized
	}
	var row AssignmentRow
	err := assignmentQuery(conn, ownerID, executorID, nodeRegion, now).
		Where("d.project_id = ? AND d.id = ? AND r.revision = ?", projectID, deploymentID, revision).
		Take(&row).Error
	return row, mapNotFound(err)
}

func assignmentQuery(conn *gorm.DB, ownerID uint64, executorID, nodeRegion uint, now time.Time) *gorm.DB {
	return conn.Table("of_compute_deployments AS d").
		Select(`d.id, d.project_id, d.upload_id, d.runtime, d.package_sha256, d.package_size, d.source, d.source_ref, d.created_at, d.last_targeted_at,
			r.revision, r.attempt, p.runtime_generation, (target.deployment_id IS NOT NULL) AS target, r.serving AS active`).
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Joins("JOIN of_compute_replicas AS r ON r.deployment_id = d.id").
		Joins("LEFT JOIN of_compute_targets AS target ON target.project_id = p.id AND target.region_id = r.region_id AND target.deployment_id = d.id AND target.revision = r.revision AND r.retire_at IS NULL").
		Where("d.upload_id > 0 AND p.stopped = ? AND p.owner_user_id = ? AND r.executor_node_id = ?", false, ownerID, executorID).
		Where("(r.retire_at > ? OR (r.retire_at IS NULL AND r.region_id = ? AND (r.serving OR target.deployment_id IS NOT NULL)))", now, nodeRegion)
}

// UpdateClaimedAttempt advances the preparation attempt if previousAttempt matches.
func UpdateClaimedAttempt(ctx context.Context, deploymentID, executorID uint, nextAttempt uint64) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&ReplicaRow{}).Where("deployment_id = ? AND executor_node_id = ?", deploymentID, executorID).
		Updates(map[string]any{"attempt": nextAttempt, colReportSequence: 0, colReadyUntil: nil}).Error
}

// SetReplicaReadiness records a monotonic readiness report and promotes active serving targets.
func SetReplicaReadiness(ctx context.Context, projectID, deploymentID, executorID uint, sequence uint64, until *time.Time, promote bool, now time.Time) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	result := conn.Model(&ReplicaRow{}).
		Where("deployment_id = ? AND executor_node_id = ? AND report_sequence < ?", deploymentID, executorID, sequence).
		Updates(map[string]any{colReadyUntil: until, colReportSequence: sequence})
	if result.Error == nil && result.RowsAffected == 0 {
		return ErrReportSuperseded
	}
	if result.Error != nil || !promote {
		return result.Error
	}
	drainUntil := now.Add(protocol.ComputeGrantTTL + 15*time.Second)
	if err := conn.Model(&ReplicaRow{}).
		Where("executor_node_id = ? AND deployment_id <> ? AND retire_at IS NULL", executorID, deploymentID).
		Where("deployment_id IN (?)", conn.Model(&DeploymentRow{}).Select("id").Where("project_id = ?", projectID)).
		Where("serving = ?", true).
		Updates(map[string]any{colServing: false, colRetireAt: drainUntil}).Error; err != nil {
		return err
	}
	return conn.Model(&ReplicaRow{}).Where("deployment_id = ? AND executor_node_id = ?", deploymentID, executorID).
		UpdateColumn(colServing, true).Error
}

// ComputeMetricProjects maps deployment IDs placed on executorID to their project IDs.
func ComputeMetricProjects(ctx context.Context, executorID uint, deploymentIDs []uint) (map[uint]uint, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []struct{ DeploymentID, ProjectID uint }
	err := conn.Table("of_compute_replicas AS r").
		Select("r.deployment_id, d.project_id").
		Joins("JOIN of_compute_deployments AS d ON d.id = r.deployment_id").
		Where("r.executor_node_id = ? AND r.deployment_id IN ?", executorID, deploymentIDs).
		Scan(&rows).Error
	projects := make(map[uint]uint, len(rows))
	for _, row := range rows {
		projects[row.DeploymentID] = row.ProjectID
	}
	return projects, err
}

// DrainAndDeleteOutOfRegionReplicas drains serving replicas outside nodeRegion and deletes non-serving stale ones.
func DrainAndDeleteOutOfRegionReplicas(ctx context.Context, executorID, nodeRegion uint, now, drainUntil time.Time) error {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if err := conn.Session(&gorm.Session{}).Model(&ReplicaRow{}).
		Where("executor_node_id = ? AND region_id <> ? AND retire_at IS NULL AND serving = ? AND ready_until > ?",
			executorID, nodeRegion, true, now).
		Updates(map[string]any{colServing: false, colRetireAt: drainUntil}).Error; err != nil {
		return err
	}
	return conn.Session(&gorm.Session{}).
		Where("executor_node_id = ? AND region_id <> ? AND retire_at IS NULL", executorID, nodeRegion).
		Delete(&ReplicaRow{}).Error
}

// ListMissingTargetsForExecutor finds regional targets eligible for executorID that are not yet assigned.
func ListMissingTargetsForExecutor(ctx context.Context, ownerID uint64, executorID, nodeRegion uint) ([]TargetRow, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var targets []TargetRow
	err := conn.Session(&gorm.Session{}).Table("of_compute_targets AS target").Select("target.*").
		Joins("JOIN of_compute_projects AS p ON p.id = target.project_id").
		Where("p.owner_user_id = ? AND p.stopped = ? AND target.region_id = ?", ownerID, false, nodeRegion).
		Where(`(NOT EXISTS (
			SELECT 1 FROM of_compute_target_nodes AS member WHERE member.project_id = target.project_id AND member.region_id = target.region_id
		) OR EXISTS (
			SELECT 1 FROM of_compute_target_nodes AS member WHERE member.project_id = target.project_id AND member.region_id = target.region_id AND member.node_id = ?
		))`, executorID).
		Where(`NOT EXISTS (SELECT 1 FROM of_compute_replicas AS r WHERE r.deployment_id = target.deployment_id
			AND r.executor_node_id = ? AND r.region_id = target.region_id AND (r.serving OR r.revision = target.revision) AND r.retire_at IS NULL)`, executorID).
		Order("target.project_id").
		Find(&targets).Error
	return targets, err
}

// FindTargetForAssignment reloads a target inside an assignment transaction if executorID is a valid member.
func FindTargetForAssignment(ctx context.Context, projectID, regionID, executorID uint) (TargetRow, bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return TargetRow{}, false, db.ErrDatabaseNotInitialized
	}
	var target TargetRow
	err := conn.Table("of_compute_targets AS target").Select("target.*").
		Where("target.project_id = ? AND target.region_id = ?", projectID, regionID).
		Where(`(NOT EXISTS (
			SELECT 1 FROM of_compute_target_nodes AS member WHERE member.project_id = target.project_id AND member.region_id = target.region_id
		) OR EXISTS (
			SELECT 1 FROM of_compute_target_nodes AS member WHERE member.project_id = target.project_id AND member.region_id = target.region_id AND member.node_id = ?
		))`, executorID).
		Take(&target).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return TargetRow{}, false, nil
	}
	return target, err == nil, err
}

// UpsertAssignedReplica inserts or updates a target replica assignment without clobbering active serving versions.
func UpsertAssignedReplica(ctx context.Context, executorID uint, target TargetRow) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	replica := ReplicaRow{
		DeploymentID:   target.DeploymentID,
		ExecutorNodeID: executorID,
		RegionID:       target.RegionID,
		Revision:       target.Revision,
	}
	return conn.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "deployment_id"}, {Name: "executor_node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"region_id", "revision", "attempt", colReportSequence,
			colReadyUntil, colServing, colRetireAt,
		}),
		Where: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: `of_compute_replicas.region_id <> excluded.region_id
			OR (NOT of_compute_replicas.serving AND of_compute_replicas.revision <> excluded.revision)
			OR of_compute_replicas.retire_at IS NOT NULL`}}},
	}).Create(&replica).Error
}

// ListRoutingTargets returns active non-stopped regional targets owned by ownerID.
func ListRoutingTargets(ctx context.Context, ownerID uint64, rolling bool) ([]TargetReleaseRow, error) {
	if ownerID == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := conn.Table("of_compute_targets AS target").
		Select("target.project_id, target.region_id, target.deployment_id, target.revision").
		Joins("JOIN of_compute_projects AS p ON p.id = target.project_id AND p.owner_user_id = ? AND p.stopped = ?", ownerID, false)
	if !rolling {
		query = query.Where("target.region_id = 0")
	}
	var rows []TargetReleaseRow
	err := query.Order("target.project_id, target.region_id").Scan(&rows).Error
	return rows, err
}

// ListServingReplicas returns currently serving ready replicas owned by ownerID.
func ListServingReplicas(ctx context.Context, ownerID uint64, now time.Time, rolling bool) ([]ServingReplicaRow, error) {
	if ownerID == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := conn.Table("of_compute_replicas AS r").
		Select("d.project_id, d.id AS deployment_id, r.executor_node_id, r.region_id, r.ready_until").
		Joins("JOIN of_compute_deployments AS d ON d.id = r.deployment_id AND d.upload_id > 0").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id AND p.owner_user_id = ? AND p.stopped = ?", ownerID, false).
		Where("r.serving = ? AND r.ready_until > ? AND r.retire_at IS NULL", true, now)
	if !rolling {
		query = query.Where("r.region_id = 0")
	}
	var rows []ServingReplicaRow
	err := query.Order("d.project_id, r.region_id, r.executor_node_id").Scan(&rows).Error
	return rows, err
}

const obsoleteComputePackages = `d.upload_id > 0 AND d.last_targeted_at < ?
	AND NOT EXISTS (SELECT 1 FROM of_compute_targets AS target WHERE target.deployment_id = d.id)
	AND NOT EXISTS (SELECT 1 FROM of_compute_replicas AS r WHERE r.deployment_id = d.id AND (
		r.retire_at > ? OR (r.retire_at IS NULL AND r.ready_until > ? AND r.serving)))`

// ListObsoletePackages finds targeted deployments whose targets and invocation leases have drained.
func ListObsoletePackages(ctx context.Context, now, cutoff time.Time, after uint, limit int) ([]DeploymentRow, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var items []DeploymentRow
	err := conn.Table("of_compute_deployments AS d").Select("d.id, d.project_id").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Where("d.id > ?", after).Where(obsoleteComputePackages, cutoff, now, cutoff).
		Order("d.id").Limit(limit).Scan(&items).Error
	return items, err
}

// DetachObsoletePackage locks the project, verifies obsolescence, and clears upload_id inside an active transaction.
func DetachObsoletePackage(ctx context.Context, projectID, deploymentID uint, now, cutoff time.Time) (uint64, error) {
	if _, err := LockProject(ctx, projectID); err != nil {
		return 0, err
	}
	conn := db.DB(ctx)
	var uploadID uint64
	err := conn.Table("of_compute_deployments AS d").Select("d.upload_id").
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Where("d.id = ? AND d.project_id = ?", deploymentID, projectID).
		Where(obsoleteComputePackages, cutoff, now, cutoff).Scan(&uploadID).Error
	if err != nil || uploadID == 0 {
		return 0, err
	}
	err = conn.Model(&DeploymentRow{}).Where("id = ?", deploymentID).UpdateColumn("upload_id", 0).Error
	return uploadID, err
}
