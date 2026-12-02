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

const (
	computeReadyUntilColumn     = "ready_until"
	computeReportSequenceColumn = "report_sequence"
	computeServingColumn        = "serving"
	computeReservationAvailable = "(r.reserved_until IS NULL OR r.reserved_until > ?)"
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
	conn := db.DB(ctx)
	if err := computeList(conn.Session(&gorm.Session{}).Model(&model.ComputeProject{}), before, limit).Find(&items).Error; err != nil {
		return nil, err
	}
	return items, loadComputeTargets(conn, items)
}

// GetComputeProject loads the project and its release pointers.
func GetComputeProject(ctx context.Context, projectID uint) (model.ComputeProject, error) {
	projects := make([]model.ComputeProject, 1)
	conn := db.DB(ctx)
	if err := conn.Session(&gorm.Session{}).First(&projects[0], projectID).Error; err != nil {
		return projects[0], err
	}
	err := loadComputeTargets(conn, projects)
	return projects[0], err
}

// ListComputeDeployments returns the immutable deployment history with preparation status.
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
		if item.ExecutorNodeID == replica.ExecutorNodeID {
			item.Preparation = replica
		}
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
		if err := rejectManualComputeRelease(tx, projectID); err != nil {
			return err
		}
		now := time.Now().UTC()
		if pointsToDeployment(project.PendingDeploymentID, deploymentID) {
			var live int64
			if err := tx.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND revision = ?", deploymentID, revision).
				Where("reserved_until IS NULL OR reserved_until > ?", now).Count(&live).Error; err != nil || live > 0 {
				return err
			}
		}
		var deployment model.ComputeDeployment
		if err := tx.Where("id = ? AND project_id = ? AND upload_id > 0", deploymentID, project.ID).Take(&deployment).Error; err != nil {
			return err
		}
		if pointsToDeployment(project.ActiveDeploymentID, deploymentID) {
			if project.PendingDeploymentID != nil {
				return ErrComputeIntentChanged
			}
			return restoreComputeReplicas(tx, project, &deployment, now)
		}
		if deployment.DrainingUntil != nil && deployment.DrainingUntil.After(now) {
			return ErrComputeIntentChanged
		}
		nodes, err := reserveComputeExecutors(tx, project.OwnerUserID, &deployment, now)
		if err != nil {
			return err
		}
		if deployment.ExecutorNodeID != nodes[0] {
			if err := tx.Model(&deployment).Update("executor_node_id", nodes[0]).Error; err != nil {
				return err
			}
		}
		project.IntentRevision++
		project.PendingDeploymentID = &deploymentID
		expiry := now.Add(computePreparationTTL)
		replicas := make([]model.ComputePreparation, 0, len(nodes))
		for _, id := range nodes {
			replicas = append(replicas, model.ComputePreparation{DeploymentID: deploymentID, ExecutorNodeID: id, Revision: project.IntentRevision, ReservedUntil: &expiry})
		}
		if err := tx.Where("deployment_id = ?", deploymentID).Delete(&model.ComputePreparation{}).Error; err != nil {
			return err
		}
		if err := tx.Create(&replicas).Error; err != nil {
			return err
		}
		return tx.Select("intent_revision", "pending_deployment_id", "updated_at").Updates(project).Error
	})
}

// ActivateComputeDeployment requires an unchanged intent and a current readiness lease.
func ActivateComputeDeployment(ctx context.Context, projectID, deploymentID uint, revision uint64) (model.ComputeProject, error) {
	return updateComputeIntent(ctx, projectID, revision, func(tx *gorm.DB, project *model.ComputeProject) error {
		if err := rejectManualComputeRelease(tx, projectID); err != nil {
			return err
		}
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
		// Serialize promotion with competing reservations, including at the reservation deadline.
		var lockedNodes []uint
		if err := tx.Model(&model.OpenFlareNode{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("id IN (?)", tx.Model(&model.ComputePreparation{}).Select("executor_node_id").Where("deployment_id = ?", deploymentID)).
			Order("id").Pluck("id", &lockedNodes).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		var leases []model.ComputePreparation
		if err := eligibleComputeReplicas(tx.Model(&model.ComputePreparation{}).Table("of_compute_replicas AS r")).
			Select("r.*").Where("n.owner_user_id = ? AND r.deployment_id = ? AND r.revision = ? AND r.ready_until IS NOT NULL", project.OwnerUserID, deploymentID, revision).
			Where("r.reserved_until IS NULL OR r.reserved_until > ?", now).Find(&leases).Error; err != nil {
			return err
		}
		ready := make([]uint, 0, len(leases))
		for _, lease := range leases {
			if lease.ReadyUntil.After(now) {
				ready = append(ready, lease.ExecutorNodeID)
			}
		}
		if len(ready) < deployment.Placement.RequiredReady() {
			return ErrComputeNotReady
		}
		if err := ensureComputeIngress(tx, project, ready, now); err != nil {
			return err
		}
		if project.ActiveDeploymentID != nil {
			// Existing grants remain usable while the old ingress view drains.
			until := now.Add(protocol.ComputeGrantTTL + 15*time.Second)
			if err := tx.Model(&model.ComputeDeployment{}).Where("id = ?", *project.ActiveDeploymentID).
				UpdateColumn("draining_until", until).Error; err != nil {
				return err
			}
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
		now := time.Now().UTC()
		if err := tx.Model(&model.ComputeDeployment{}).Where("project_id = ? AND last_targeted_at IS NOT NULL", projectID).
			UpdateColumn(computeTargetedAtColumn, now).Error; err != nil {
			return err
		}
		removed := tx.Where("project_id = ?", projectID).Delete(&model.ComputeTarget{})
		if removed.Error != nil {
			return removed.Error
		}
		if err := tx.Where("region_id IS NOT NULL AND deployment_id IN (?)", tx.Model(&model.ComputeDeployment{}).
			Select("id").Where("project_id = ?", projectID)).Delete(&model.ComputePreparation{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ComputeDeployment{}).Where("project_id = ? AND draining_until IS NOT NULL", projectID).
			UpdateColumn("draining_until", nil).Error; err != nil {
			return err
		}
		if project.ActiveDeploymentID == nil && project.PendingDeploymentID == nil && removed.RowsAffected == 0 {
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
	err := RunInTransaction(db.WithPrimaryReads(ctx), func(tx *gorm.DB) error {
		if err := lockComputeProject(tx, projectID, &project); err != nil {
			return err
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
		// SQLite has no row lock. Take the write lock before reading an intent or capacity.
		if err := tx.Model(&model.ComputeProject{}).Where("id = ?", projectID).
			UpdateColumn("intent_revision", gorm.Expr("intent_revision")).Error; err != nil {
			return err
		}
	}
	return tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(project, projectID).Error
}

func pointsToDeployment(pointer *uint, deploymentID uint) bool {
	return pointer != nil && *pointer == deploymentID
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
	ProjectID           uint
	DeploymentID        uint
	ReleaseSequence     uint64
	NodeID              uint
	NodeType            string
	ReadyUntil          time.Time
	ConnectionMode      model.ComputeConnectionMode
	HostFingerprint     string
	InvokeSocket        string
	DirectURL           string
	AdvertisedDirectURL string
	Capabilities        string
	NodeToken           string `json:"-"`
	LoadSampleAt        *time.Time
	Capacity            string
	RegionID            uint
	TargetDeploymentID  uint
}

// ListComputeRoutingSnapshot reads published releases and their eligible replicas in one statement.
func ListComputeRoutingSnapshot(ctx context.Context, ownerID uint64, now time.Time) ([]model.ComputeRelease, []ReadyComputeReplica, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, nil, errors.New(errDatabaseNotInitialized)
	}
	var rows []ReadyComputeReplica
	err := conn.Table("of_compute_projects AS p").
		Select(`p.id AS project_id, p.active_deployment_id AS deployment_id, p.release_sequence, r.ready_until, n.id AS node_id, n.node_type,
			n.compute_connection_mode AS connection_mode, n.host_fingerprint AS host_fingerprint, n.compute_invoke_socket AS invoke_socket,
			n.compute_direct_url AS direct_url, n.compute_advertised_direct_url AS advertised_direct_url,
			n.capabilities_json AS capabilities, n.access_token AS node_token, n.compute_capacity_at AS load_sample_at, n.compute_capacity_json AS capacity`).
		Joins("JOIN of_compute_deployments AS d ON d.id = p.active_deployment_id AND d.project_id = p.id AND d.upload_id > 0").
		Joins(`LEFT JOIN of_compute_replicas AS r ON r.deployment_id = d.id AND r.region_id IS NULL AND r.retire_at IS NULL AND r.ready_until > ?
			AND EXISTS (SELECT 1 FROM of_proxy_routes AS site WHERE site.compute_project_id = p.id AND site.upstream_type = ? AND site.enabled = ?)`, now, "compute", true).
		Joins(`LEFT JOIN of_nodes AS n ON n.id = r.executor_node_id AND n.node_type IN ('edge_node', ?)
			AND n.engine = 'pingora' AND n.quarantined_at IS NULL AND n.owner_user_id = p.owner_user_id`, model.OpenFlareComputeNodeType).
		Where("p.owner_user_id = ? AND p.active_deployment_id IS NOT NULL", ownerID).
		Order("p.id, CASE WHEN d.executor_node_id = r.executor_node_id THEN 0 ELSE 1 END, r.executor_node_id").Scan(&rows).Error
	if err != nil {
		return nil, nil, err
	}

	releases := make([]model.ComputeRelease, 0)
	for _, row := range rows {
		if len(releases) == 0 || releases[len(releases)-1].ProjectID != row.ProjectID {
			releases = append(releases, model.ComputeRelease{
				ProjectID: row.ProjectID, DeploymentID: row.DeploymentID, ReleaseSequence: row.ReleaseSequence,
			})
		}
	}
	return releases, slices.DeleteFunc(rows, func(row ReadyComputeReplica) bool { return row.NodeID == 0 }), nil
}

// ListComputeMeshEdges locates live Edge nodes on the requested executor hosts.
func ListComputeMeshEdges(ctx context.Context, ownerID uint64, hosts []string, since time.Time) ([]model.OpenFlareNode, error) {
	if len(hosts) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var edges []model.OpenFlareNode
	err := conn.Select("node_id, host_fingerprint, capabilities_json").
		Where("owner_user_id = ? AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL AND ofc_peer_port > 0", ownerID).
		Where("(owner_user_id <> 0 OR network_group <> '') AND host_fingerprint IN ? AND last_seen_at >= ?", hosts, since).
		Order("node_id").Find(&edges).Error
	return edges, err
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
			r.revision, r.attempt, (target.deployment_id IS NOT NULL) AS target,
			(COALESCE(p.active_deployment_id = d.id AND r.region_id IS NULL, FALSE) OR r.serving) AS active`).
		Joins("JOIN of_compute_projects AS p ON p.id = d.project_id").
		Joins("JOIN of_compute_replicas AS r ON r.deployment_id = d.id")).
		Joins("LEFT JOIN of_compute_targets AS target ON target.project_id = p.id AND target.region_id = r.region_id AND target.deployment_id = d.id AND target.revision = r.revision AND r.retire_at IS NULL").
		Where("d.upload_id > 0").
		Where("r.executor_node_id = ? AND n.access_token = ? AND n.owner_user_id = p.owner_user_id", node.ID, node.AccessToken).
		Where(`(r.retire_at > ? OR (r.retire_at IS NULL AND ((r.region_id IS NULL AND
			(p.active_deployment_id = d.id OR d.draining_until > ? OR (p.pending_deployment_id = d.id AND `+computeReservationAvailable+`))) OR
			(r.region_id = `+computeNodeRegion+` AND (r.serving OR target.deployment_id IS NOT NULL)))))`, now, now, now)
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
