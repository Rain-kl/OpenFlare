// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	computeReadyUntilColumn     = "ready_until"
	computeReportSequenceColumn = "report_sequence"
	computeServingColumn        = "serving"
)

var (
	// ErrComputeIntentChanged indicates the supplied release revision or target is stale.
	ErrComputeIntentChanged = errors.New("compute intent changed")
	// ErrComputeAttemptChanged indicates the executor attempt has been fenced.
	ErrComputeAttemptChanged = errors.New("compute preparation attempt changed")
	// ErrComputeReportSuperseded indicates a newer report already arrived.
	ErrComputeReportSuperseded = errors.New("compute readiness report superseded")
	// ErrComputeProjectInUse indicates that a site still points to the application.
	ErrComputeProjectInUse = errors.New("compute project is bound to a site")
	// ErrComputeRuntimeState indicates that the project cannot perform the requested action.
	ErrComputeRuntimeState = errors.New("compute runtime action is unavailable")
)

// CreateComputeProject creates the project with no regional targets.
func CreateComputeProject(ctx context.Context, project *model.ComputeProject) error {
	return db.DB(ctx).Create(project).Error
}

// ComputeProjectList describes a filtered page of applications.
type ComputeProjectList struct {
	Before uint
	Limit  int
	Offset int
	Search string
	Status string
	Sort   string
}

// ListComputeProjects returns a bounded page of applications and their deployment targets.
func ListComputeProjects(ctx context.Context, input ComputeProjectList) ([]model.ComputeProject, error) {
	items := make([]model.ComputeProject, 0)
	conn := db.DB(ctx)
	query := conn.Session(&gorm.Session{}).Model(&model.ComputeProject{})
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
	return items, loadComputeTargets(conn, items)
}

// GetComputeProject loads the project and its regional targets.
func GetComputeProject(ctx context.Context, projectID uint) (model.ComputeProject, error) {
	projects := make([]model.ComputeProject, 1)
	conn := db.DB(ctx)
	if err := conn.Session(&gorm.Session{}).First(&projects[0], projectID).Error; err != nil {
		return projects[0], err
	}
	err := loadComputeTargets(conn, projects)
	return projects[0], err
}

// RenameComputeProject changes an application name independently of the deployment revision.
func RenameComputeProject(ctx context.Context, ownerID uint64, projectID uint, name string) (model.ComputeProject, error) {
	var project model.ComputeProject
	err := RunInTransaction(db.WithPrimaryReads(ctx), func(tx *gorm.DB) error {
		if err := lockComputeProject(tx, projectID, &project); err != nil {
			return err
		}
		if ownerID == 0 || project.OwnerUserID != ownerID {
			return gorm.ErrRecordNotFound
		}
		if project.Name != name {
			project.Name = name
			if err := tx.Select("name", "updated_at").Updates(&project).Error; err != nil {
				return err
			}
		}
		return withComputeTargetNodes(tx).Where("project_id = ?", projectID).Order("region_id").Find(&project.Targets).Error
	})
	return project, err
}

// DeleteComputeProject removes an unbound application and releases its packages in the same transaction.
func DeleteComputeProject(ctx context.Context, ownerID uint64, projectID uint, removePackages func(*gorm.DB, []uint64) error) error {
	return RunInTransaction(db.WithPrimaryReads(ctx), func(tx *gorm.DB) error {
		var project model.ComputeProject
		if err := lockComputeProject(tx, projectID, &project); err != nil {
			return err
		}
		if ownerID == 0 || project.OwnerUserID != ownerID {
			return gorm.ErrRecordNotFound
		}
		var routes int64
		if err := tx.Model(&model.ProxyRoute{}).Where("compute_project_id = ?", projectID).Count(&routes).Error; err != nil {
			return err
		}
		if routes > 0 {
			return ErrComputeProjectInUse
		}
		if _, err := clearComputeProjectTargets(tx, projectID); err != nil {
			return err
		}
		var uploads []uint64
		if err := tx.Model(&model.ComputeDeployment{}).Where("project_id = ? AND upload_id > 0", projectID).
			Order("upload_id").Distinct("upload_id").Pluck("upload_id", &uploads).Error; err != nil {
			return err
		}
		if err := removePackages(tx, uploads); err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&model.ComputeDeployment{}).Error; err != nil {
			return err
		}
		return tx.Delete(&project).Error
	})
}

// ListComputeDeployments returns the immutable deployment history and replica status.
func ListComputeDeployments(ctx context.Context, projectID, before uint, limit int) ([]model.ComputeDeploymentView, error) {
	conn := db.DB(ctx).Session(&gorm.Session{})
	var deployments []model.ComputeDeployment
	if err := computeList(conn.Where("project_id = ?", projectID), before, limit).Find(&deployments).Error; err != nil {
		return nil, err
	}
	return describeComputeDeployments(conn, deployments)
}

// GetComputeDeploymentView loads one version belonging to the requested application.
func GetComputeDeploymentView(ctx context.Context, projectID, deploymentID uint) (model.ComputeDeploymentView, error) {
	conn := db.DB(ctx).Session(&gorm.Session{})
	var deployment model.ComputeDeployment
	if err := conn.Where("project_id = ?", projectID).First(&deployment, deploymentID).Error; err != nil {
		return model.ComputeDeploymentView{}, err
	}
	items, err := describeComputeDeployments(conn, []model.ComputeDeployment{deployment})
	if err != nil {
		return model.ComputeDeploymentView{}, err
	}
	return items[0], nil
}

func describeComputeDeployments(conn *gorm.DB, deployments []model.ComputeDeployment) ([]model.ComputeDeploymentView, error) {
	items := make([]model.ComputeDeploymentView, len(deployments))
	if len(deployments) == 0 {
		return items, nil
	}
	indices := make(map[uint]int, len(deployments))
	ids := make([]uint, 0, len(deployments))
	for i, deployment := range deployments {
		items[i].ComputeDeployment = deployment
		items[i].PackageRetired = deployment.UploadID == 0
		indices[deployment.ID] = i
		ids = append(ids, deployment.ID)
	}
	var replicas []model.ComputePreparation
	if err := conn.Where("deployment_id IN ?", ids).Order("executor_node_id").Find(&replicas).Error; err != nil {
		return nil, err
	}
	for _, replica := range replicas {
		item := &items[indices[replica.DeploymentID]]
		item.Replicas = append(item.Replicas, replica)
	}
	return items, nil
}

func computeList(query *gorm.DB, before uint, limit int) *gorm.DB {
	if before != 0 {
		query = query.Where("id < ?", before)
	}
	return query.Order("id DESC").Limit(limit)
}

// CreateComputeDeployment checks the stored object before linking it to history.
func CreateComputeDeployment(ctx context.Context, deployment *model.ComputeDeployment, uploadType string) error {
	return RunInTransaction(ctx, func(tx *gorm.DB) error {
		var project model.ComputeProject
		if err := lockComputeProject(tx, deployment.ProjectID, &project); err != nil {
			return err
		}
		stored, err := GetUploadByIDForUpdateTx(tx, deployment.UploadID)
		if err != nil {
			return err
		}
		if stored.Type != uploadType || stored.Status != model.UploadStatusUsed || stored.Hash != deployment.PackageSHA256 || stored.FileSize != deployment.PackageSize {
			return gorm.ErrRecordNotFound
		}
		return tx.Create(deployment).Error
	})
}

// HasComputeDeploymentUploadTx checks whether cleanup would remove a referenced upload.
func HasComputeDeploymentUploadTx(tx *gorm.DB, uploadID uint64) (bool, error) {
	var count int64
	err := tx.Model(&model.ComputeDeployment{}).Where("upload_id = ?", uploadID).Count(&count).Error
	return count != 0, err
}

// RevokeComputeProject clears all regional targets and fences previous intent revisions.
func RevokeComputeProject(ctx context.Context, ownerID uint64, projectID uint, revision uint64) (model.ComputeProject, error) {
	return updateComputeIntent(ctx, ownerID, projectID, revision, func(tx *gorm.DB, project *model.ComputeProject) error {
		now := time.Now().UTC()
		if err := tx.Model(&model.ComputeDeployment{}).Where("project_id = ? AND last_targeted_at IS NOT NULL", projectID).
			UpdateColumn(computeTargetedAtColumn, now).Error; err != nil {
			return err
		}
		changed, err := clearComputeProjectTargets(tx, projectID)
		if err != nil || !changed {
			return err
		}
		project.IntentRevision++
		project.Stopped = false
		return tx.Select("intent_revision", "stopped", "updated_at").Updates(project).Error
	})
}

// ChangeComputeRuntime applies a project-wide lifecycle action without changing deployment targets.
func ChangeComputeRuntime(ctx context.Context, ownerID uint64, projectID uint, revision uint64, action string) (model.ComputeProject, error) {
	return updateComputeIntent(ctx, ownerID, projectID, revision, func(tx *gorm.DB, project *model.ComputeProject) error {
		targets := tx.Where("project_id = ?", projectID)
		if err := withComputeTargetNodes(targets).Order("region_id").Find(&project.Targets).Error; err != nil {
			return err
		}
		if len(project.Targets) == 0 || (action == "restart" && project.Stopped) {
			return ErrComputeRuntimeState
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
		if err := tx.Model(&model.ComputeTarget{}).Where("project_id = ?", projectID).
			UpdateColumn("revision", project.IntentRevision).Error; err != nil {
			return err
		}
		if err := tx.Where("deployment_id IN (?)", tx.Model(&model.ComputeDeployment{}).Select("id").Where("project_id = ?", projectID)).
			Delete(&model.ComputePreparation{}).Error; err != nil {
			return err
		}
		for index := range project.Targets {
			project.Targets[index].Revision = project.IntentRevision
		}
		return tx.Select("intent_revision", "stopped", "runtime_generation", "updated_at").Updates(project).Error
	})
}

func clearComputeProjectTargets(tx *gorm.DB, projectID uint) (bool, error) {
	if err := tx.Where("project_id = ?", projectID).Delete(&model.ComputeTargetNode{}).Error; err != nil {
		return false, err
	}
	targets := tx.Where("project_id = ?", projectID).Delete(&model.ComputeTarget{})
	if targets.Error != nil {
		return false, targets.Error
	}
	replicas := tx.Where("deployment_id IN (?)", tx.Model(&model.ComputeDeployment{}).
		Select("id").Where("project_id = ?", projectID)).Delete(&model.ComputePreparation{})
	return targets.RowsAffected > 0 || replicas.RowsAffected > 0, replicas.Error
}

func updateComputeIntent(ctx context.Context, ownerID uint64, projectID uint, revision uint64, update func(*gorm.DB, *model.ComputeProject) error) (model.ComputeProject, error) {
	var project model.ComputeProject
	err := RunInTransaction(db.WithPrimaryReads(ctx), func(tx *gorm.DB) error {
		if err := lockComputeProject(tx, projectID, &project); err != nil {
			return err
		}
		if ownerID == 0 || project.OwnerUserID != ownerID {
			return gorm.ErrRecordNotFound
		}
		if project.IntentRevision != revision {
			return ErrComputeIntentChanged
		}
		return update(tx, &project)
	})
	return project, err
}

func lockComputeProject(tx *gorm.DB, projectID uint, project *model.ComputeProject) error {
	if tx.Name() == sqliteDialect {
		// SQLite has no row lock. Take the write lock before reading an intent or target.
		if err := tx.Model(&model.ComputeProject{}).Where("id = ?", projectID).
			UpdateColumn("intent_revision", gorm.Expr("intent_revision")).Error; err != nil {
			return err
		}
	}
	return tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(project, projectID).Error
}

func eligibleComputeReplicas(query *gorm.DB) *gorm.DB {
	return query.Joins(`JOIN of_nodes AS n ON n.id = r.executor_node_id AND n.node_type IN ('edge_node', ?)
		AND n.engine = 'pingora' AND n.quarantined_at IS NULL`, model.OpenFlareComputeNodeType)
}

// ListComputeAssignments lists current work for the authenticated execution node.
func ListComputeAssignments(ctx context.Context, node *model.OpenFlareNode) ([]model.ComputeAssignment, error) {
	assignments := make([]model.ComputeAssignment, 0)
	err := computeAssignments(db.DB(db.WithPrimaryReads(ctx)), node).Order("d.id ASC").Find(&assignments).Error
	return assignments, err
}

// ReadyComputeReplica describes the current execution lease and executor onboarding metadata.
type ReadyComputeReplica struct {
	ProjectID          uint
	DeploymentID       uint
	ReleaseSequence    uint64
	NodeID             uint
	NodeType           string
	ReadyUntil         time.Time
	HostFingerprint    string
	InvokeSocket       string
	Capabilities       string
	NodeToken          string `json:"-"`
	LoadSampleAt       *time.Time
	Capacity           string
	RegionID           uint
	TargetDeploymentID uint
}

// GetComputeAssignment limits access to an exact assigned version and revision.
func GetComputeAssignment(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision uint64) (model.ComputeAssignment, error) {
	return getComputeAssignment(db.DB(db.WithPrimaryReads(ctx)), node, projectID, deploymentID, revision)
}

func getComputeAssignment(conn *gorm.DB, node *model.OpenFlareNode, projectID, deploymentID uint, revision uint64) (model.ComputeAssignment, error) {
	var assignment model.ComputeAssignment
	err := computeAssignments(conn, node).
		Where("d.project_id = ? AND d.id = ? AND r.revision = ?", projectID, deploymentID, revision).
		Take(&assignment).Error
	return assignment, err
}

func computeAssignments(conn *gorm.DB, node *model.OpenFlareNode) *gorm.DB {
	now := time.Now().UTC()
	return eligibleComputeReplicas(conn.Table("of_compute_deployments AS d").
		Select(`d.id, d.project_id, r.executor_node_id, d.upload_id, d.runtime, d.package_sha256, d.package_size, d.created_at,
			r.revision, r.attempt, p.runtime_generation, (target.deployment_id IS NOT NULL) AS target, r.serving AS active`).
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Joins("JOIN of_compute_replicas AS r ON r.deployment_id = d.id")).
		Joins("LEFT JOIN of_compute_targets AS target ON target.project_id = p.id AND target.region_id = r.region_id AND target.deployment_id = d.id AND target.revision = r.revision AND r.retire_at IS NULL").
		Where("d.upload_id > 0 AND p.stopped = ?", false).
		Where("r.executor_node_id = ? AND n.access_token = ? AND n.owner_user_id = p.owner_user_id", node.ID, node.AccessToken).
		Where("(r.retire_at > ? OR (r.retire_at IS NULL AND r.region_id = "+computeNodeRegion+" AND (r.serving OR target.deployment_id IS NOT NULL)))", now)
}

// ClaimComputePreparation fences an older executor before a new process starts loading.
func ClaimComputePreparation(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision, previousAttempt uint64) (uint64, error) {
	var attempt uint64
	err := changeComputePreparation(ctx, node, projectID, deploymentID, revision, func(tx *gorm.DB, assignment model.ComputeAssignment) error {
		if previousAttempt != assignment.Attempt {
			return ErrComputeAttemptChanged
		}
		attempt = assignment.Attempt + 1
		return tx.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", deploymentID, node.ID).
			Updates(map[string]any{"attempt": attempt, computeReportSequenceColumn: 0, computeReadyUntilColumn: nil}).Error
	})
	return attempt, err
}

// SetComputeReadiness renews or clears the lease for the currently claimed process.
func SetComputeReadiness(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision, attempt, sequence uint64, until *time.Time) error {
	return changeComputePreparation(ctx, node, projectID, deploymentID, revision, func(tx *gorm.DB, assignment model.ComputeAssignment) error {
		if attempt == 0 || attempt != assignment.Attempt {
			return ErrComputeAttemptChanged
		}
		result := tx.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ? AND report_sequence < ?", deploymentID, node.ID, sequence).
			Updates(map[string]any{computeReadyUntilColumn: until, computeReportSequenceColumn: sequence})
		if result.Error == nil && result.RowsAffected == 0 {
			return ErrComputeReportSuperseded
		}
		if result.Error != nil || until == nil || !assignment.Target || assignment.Active {
			return result.Error
		}
		if err := switchComputeReplica(tx, projectID, deploymentID, node.ID, time.Now().UTC()); err != nil {
			return err
		}
		return tx.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", deploymentID, node.ID).
			UpdateColumn(computeServingColumn, true).Error
	})
}

func changeComputePreparation(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision uint64, change func(*gorm.DB, model.ComputeAssignment) error) error {
	return RunInTransaction(db.WithPrimaryReads(ctx), func(tx *gorm.DB) error {
		var project model.ComputeProject
		if err := lockComputeProject(tx, projectID, &project); err != nil {
			return err
		}
		assignment, err := getComputeAssignment(tx, node, projectID, deploymentID, revision)
		if err != nil {
			return err
		}
		return change(tx, assignment)
	})
}

// ComputeMetricProjects attributes samples only to deployments placed on this reporter.
func ComputeMetricProjects(ctx context.Context, nodeID uint, deployments []uint) (map[uint]uint, error) {
	var rows []struct{ DeploymentID, ProjectID uint }
	err := db.DB(db.WithPrimaryReads(ctx)).Table("of_compute_replicas AS r").
		Select("r.deployment_id, d.project_id").Joins("JOIN of_compute_deployments AS d ON d.id = r.deployment_id").
		Where("r.executor_node_id = ? AND r.deployment_id IN ?", nodeID, deployments).Scan(&rows).Error
	projects := make(map[uint]uint, len(rows))
	for _, row := range rows {
		projects[row.DeploymentID] = row.ProjectID
	}
	return projects, err
}
