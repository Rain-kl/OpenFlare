// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package repository

import (
	"context"
	"errors"
	"slices"
	"time"

	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	computeReadyUntilColumn     = "ready_until"
	computeReportSequenceColumn = "report_sequence"
)

var (
	// ErrComputeIntentChanged indicates the supplied release revision or target is stale.
	ErrComputeIntentChanged = errors.New("compute intent changed")
	// ErrComputeNotReady indicates the candidate lacks a current readiness lease.
	ErrComputeNotReady = errors.New("compute target is not ready")
	// ErrComputeAttemptChanged indicates the executor attempt has been fenced.
	ErrComputeAttemptChanged = errors.New("compute preparation attempt changed")
	// ErrComputeReportSuperseded indicates a newer report already arrived.
	ErrComputeReportSuperseded = errors.New("compute readiness report superseded")
	// ErrComputeCapacityUnavailable indicates that no executor can reserve a slot for placement.
	ErrComputeCapacityUnavailable = errors.New("compute capacity unavailable")
)

// CreateComputeProject creates the project with no current assignment.
func CreateComputeProject(ctx context.Context, project *model.ComputeProject) error {
	return db.DB(ctx).Create(project).Error
}

// ListComputeProjects returns a bounded page ordered by decreasing ID.
func ListComputeProjects(ctx context.Context, before uint, limit int) ([]model.ComputeProject, error) {
	items := make([]model.ComputeProject, 0)
	err := computeList(db.DB(ctx).Model(&model.ComputeProject{}), before, limit).Find(&items).Error
	return items, err
}

// GetComputeProject loads the project and its release pointers.
func GetComputeProject(ctx context.Context, projectID uint) (model.ComputeProject, error) {
	var project model.ComputeProject
	err := db.DB(ctx).First(&project, projectID).Error
	return project, err
}

// ListComputeDeployments returns the immutable deployment history with preparation status.
func ListComputeDeployments(ctx context.Context, projectID, before uint, limit int) ([]model.ComputeDeploymentView, error) {
	items := make([]model.ComputeDeploymentView, 0)
	query := db.DB(ctx).Table("of_compute_deployments AS d").
		Select("d.*, COALESCE(r.deployment_id, 0) AS deployment_id, COALESCE(r.revision, 0) AS revision, COALESCE(r.attempt, 0) AS attempt, r.ready_until").
		Joins("LEFT JOIN of_compute_preparations AS r ON r.deployment_id = d.id").Where("d.project_id = ?", projectID)
	if before != 0 {
		query = query.Where("d.id < ?", before)
	}
	err := query.Order("d.id DESC").Limit(limit).Find(&items).Error
	return items, err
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

// PrepareComputeDeployment records a new intent and resets the target preparation.
func PrepareComputeDeployment(ctx context.Context, projectID, deploymentID uint, revision uint64) (model.ComputeProject, error) {
	return updateComputeIntent(ctx, projectID, revision, func(tx *gorm.DB, project *model.ComputeProject) error {
		if pointsToDeployment(project.PendingDeploymentID, deploymentID) {
			return nil
		}
		if pointsToDeployment(project.ActiveDeploymentID, deploymentID) {
			return ErrComputeIntentChanged
		}
		var deployment model.ComputeDeployment
		if err := tx.Where("id = ? AND project_id = ?", deploymentID, project.ID).Take(&deployment).Error; err != nil {
			return err
		}
		if err := reserveComputeExecutor(tx, &deployment); err != nil {
			return err
		}
		project.IntentRevision++
		project.PendingDeploymentID = &deploymentID
		preparation := model.ComputePreparation{DeploymentID: deploymentID, Revision: project.IntentRevision}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "deployment_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"revision", "attempt", computeReportSequenceColumn, computeReadyUntilColumn}),
		}).Create(&preparation).Error; err != nil {
			return err
		}
		return tx.Select("intent_revision", "pending_deployment_id", "updated_at").Updates(project).Error
	})
}

// ActivateComputeDeployment requires an unchanged intent and a current readiness lease.
func ActivateComputeDeployment(ctx context.Context, projectID, deploymentID uint, revision uint64) (model.ComputeProject, error) {
	return updateComputeIntent(ctx, projectID, revision, func(tx *gorm.DB, project *model.ComputeProject) error {
		if project.PendingDeploymentID == nil && pointsToDeployment(project.ActiveDeploymentID, deploymentID) {
			return nil
		}
		if !pointsToDeployment(project.PendingDeploymentID, deploymentID) {
			return ErrComputeIntentChanged
		}
		var deployment model.ComputeDeployment
		if err := tx.First(&deployment, deploymentID).Error; err != nil {
			return err
		}
		if err := computeExecutorExists(tx, deployment.ExecutorNodeID); err != nil {
			return err
		}
		var ready model.ComputePreparation
		if err := tx.First(&ready, "deployment_id = ?", deploymentID).Error; err != nil {
			return err
		}
		if ready.Revision != revision || ready.ReadyUntil == nil || !ready.ReadyUntil.After(time.Now()) {
			return ErrComputeNotReady
		}
		project.ActiveDeploymentID = &deploymentID
		project.PendingDeploymentID = nil
		project.IntentRevision++
		project.ReleaseSequence++
		return tx.Select("active_deployment_id", "pending_deployment_id", "intent_revision", "release_sequence", "updated_at").Updates(project).Error
	})
}

// RevokeComputeProject clears both assignments and fences previous intent revisions.
func RevokeComputeProject(ctx context.Context, projectID uint, revision uint64) (model.ComputeProject, error) {
	return updateComputeIntent(ctx, projectID, revision, func(tx *gorm.DB, project *model.ComputeProject) error {
		if project.ActiveDeploymentID == nil && project.PendingDeploymentID == nil {
			return nil
		}
		project.IntentRevision++
		project.ReleaseSequence++
		project.ActiveDeploymentID, project.PendingDeploymentID = nil, nil
		return tx.Select("intent_revision", "release_sequence", "active_deployment_id", "pending_deployment_id", "updated_at").Updates(project).Error
	})
}

func updateComputeIntent(ctx context.Context, projectID uint, revision uint64, update func(*gorm.DB, *model.ComputeProject) error) (model.ComputeProject, error) {
	var project model.ComputeProject
	err := RunInTransaction(ctx, func(tx *gorm.DB) error {
		if tx.Name() == "sqlite" {
			// SQLite has no row lock. Acquire its write lock before reading capacity and assignments.
			if err := tx.Model(&model.ComputeProject{}).Where("id = ?", projectID).
				UpdateColumn("intent_revision", gorm.Expr("intent_revision")).Error; err != nil {
				return err
			}
		}
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&project, projectID).Error; err != nil {
			return err
		}
		if project.IntentRevision != revision {
			return ErrComputeIntentChanged
		}
		return update(tx, &project)
	})
	return project, err
}

func pointsToDeployment(pointer *uint, deploymentID uint) bool {
	return pointer != nil && *pointer == deploymentID
}

func computeExecutorExists(tx *gorm.DB, nodeID uint) error {
	var node model.OpenFlareNode
	return tx.Select("id").Where("id = ? AND node_type IN ('edge_node', ?) AND engine = 'pingora' AND quarantined_at IS NULL", nodeID, model.OpenFlareComputeNodeType).Take(&node).Error
}

// ListComputeAssignments lists current work for the authenticated execution node.
func ListComputeAssignments(ctx context.Context, node *model.OpenFlareNode) ([]model.ComputeAssignment, error) {
	assignments := make([]model.ComputeAssignment, 0)
	err := computeAssignments(db.DB(ctx), node).Order("d.id ASC").Find(&assignments).Error
	return assignments, err
}

// ReadyRemoteComputeRelease joins the live execution lease to its active release and dedicated tunnel.
type ReadyRemoteComputeRelease struct {
	ProjectID       uint
	DeploymentID    uint
	TunnelID        uint
	ReleaseSequence uint64
	ReadyUntil      time.Time
}

// ListReadyRemoteComputeReleases returns active deployments referenced by enabled compute sites.
func ListReadyRemoteComputeReleases(ctx context.Context, now time.Time) ([]ReadyRemoteComputeRelease, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var releases []ReadyRemoteComputeRelease
	err := conn.Table("of_compute_projects AS p").
		Select("p.id AS project_id, d.id AS deployment_id, t.id AS tunnel_id, p.release_sequence, r.ready_until").
		Joins("JOIN of_compute_deployments AS d ON d.id = p.active_deployment_id AND d.project_id = p.id").
		Joins("JOIN of_compute_preparations AS r ON r.deployment_id = d.id AND r.ready_until IS NOT NULL").
		Joins("JOIN of_tunnels AS t ON t.compute_node_id = d.executor_node_id AND t.enabled = ? AND t.quarantined_at IS NULL", true).
		Joins("JOIN of_nodes AS n ON n.id = d.executor_node_id AND n.node_type = ? AND n.quarantined_at IS NULL", model.OpenFlareComputeNodeType).
		Where("EXISTS (SELECT 1 FROM of_proxy_routes AS site WHERE site.compute_project_id = p.id AND site.upstream_type = ? AND site.enabled = ?)", "compute", true).
		Order("p.id").Scan(&releases).Error
	if err != nil {
		return nil, err
	}
	// SQLite can contain leases written in the controller's local time zone by older releases.
	return slices.DeleteFunc(releases, func(release ReadyRemoteComputeRelease) bool { return !release.ReadyUntil.After(now) }), nil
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
	return conn.Table("of_compute_deployments AS d").
		Select(`d.id, d.project_id, d.executor_node_id, d.upload_id, d.runtime, d.package_sha256, d.package_size, d.created_at,
			r.revision, r.attempt, CASE WHEN p.active_deployment_id = d.id THEN TRUE ELSE FALSE END AS active`).
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id AND (d.id = p.active_deployment_id OR d.id = p.pending_deployment_id)").
		Joins("JOIN of_compute_preparations AS r ON r.deployment_id = d.id").
		Joins("JOIN of_nodes AS n ON n.id = d.executor_node_id AND n.node_type IN ('edge_node', ?) AND n.engine = 'pingora' AND n.quarantined_at IS NULL", model.OpenFlareComputeNodeType).
		Where("d.executor_node_id = ? AND n.access_token = ?", node.ID, node.AccessToken)
}

// ClaimComputePreparation fences an older executor before a new process starts loading.
func ClaimComputePreparation(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision, previousAttempt uint64) (uint64, error) {
	var attempt uint64
	err := changeComputePreparation(ctx, node, projectID, deploymentID, revision, func(tx *gorm.DB, assignment model.ComputeAssignment) error {
		if previousAttempt != assignment.Attempt {
			return ErrComputeAttemptChanged
		}
		attempt = assignment.Attempt + 1
		return tx.Model(&model.ComputePreparation{}).Where("deployment_id = ?", deploymentID).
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
		result := tx.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND report_sequence < ?", deploymentID, sequence).
			Updates(map[string]any{computeReadyUntilColumn: until, computeReportSequenceColumn: sequence})
		if result.Error == nil && result.RowsAffected == 0 {
			return ErrComputeReportSuperseded
		}
		return result.Error
	})
}

func changeComputePreparation(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision uint64, change func(*gorm.DB, model.ComputeAssignment) error) error {
	return RunInTransaction(ctx, func(tx *gorm.DB) error {
		var project model.ComputeProject
		if err := tx.Select("id").Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Where(`EXISTS (
			SELECT 1 FROM of_compute_deployments AS d
			WHERE d.id = ? AND d.project_id = of_compute_projects.id AND d.executor_node_id = ?
		)`, deploymentID, node.ID).First(&project, projectID).Error; err != nil {
			return err
		}
		assignment, err := getComputeAssignment(tx, node, projectID, deploymentID, revision)
		if err != nil {
			return err
		}
		return change(tx, assignment)
	})
}
