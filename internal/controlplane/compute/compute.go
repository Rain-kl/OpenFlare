// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/compute/internal/store"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	readinessLease        = 30 * time.Second
	packageCleanupTimeout = 5 * time.Second
)

// CreateProject validates name and creates a Compute project owned by ownerID.
func CreateProject(ctx context.Context, ownerID uint64, name string) (Project, error) {
	cleanName, err := validateProjectName(name)
	if err != nil {
		return Project{}, err
	}
	row := store.ProjectRow{Name: cleanName, OwnerUserID: ownerID}
	if err := store.CreateProject(ctx, &row); err != nil {
		return Project{}, err
	}
	return projectFromStore(row), nil
}

// ListProjects returns filtered Compute projects matching filter.
func ListProjects(ctx context.Context, filter ProjectListFilter) ([]Project, error) {
	rows, err := store.ListProjects(db.WithPrimaryReads(ctx), store.ProjectListFilter{
		Before: filter.Before,
		Limit:  filter.Limit,
		Offset: filter.Offset,
		Search: filter.Search,
		Status: filter.Status,
		Sort:   filter.Sort,
	})
	if err != nil {
		return nil, err
	}
	projects := make([]Project, 0, len(rows))
	for _, row := range rows {
		projects = append(projects, projectFromStore(row))
	}
	return projects, nil
}

// GetProject loads a Compute project and its regional targets by ID.
func GetProject(ctx context.Context, projectID uint) (Project, error) {
	row, err := store.GetProject(ctx, projectID)
	if err != nil {
		return Project{}, err
	}
	return projectFromStore(row), nil
}

// RenameProject updates a Compute project's name if owned by ownerID.
func RenameProject(ctx context.Context, ownerID uint64, projectID uint, name string) (Project, error) {
	cleanName, err := validateProjectName(name)
	if err != nil {
		return Project{}, err
	}
	row, err := store.RenameProject(db.WithPrimaryReads(ctx), ownerID, projectID, cleanName)
	if err != nil {
		return Project{}, err
	}
	return projectFromStore(row), nil
}

// DeleteProjectWithRefCheck deletes an unbound Compute project and its packages inside a shared transaction.
func DeleteProjectWithRefCheck(
	ctx context.Context,
	ownerID uint64,
	projectID uint,
	countSiteRefs func(context.Context, uint) (int64, error),
) error {
	var removedUploads []uint64
	err := db.WithinTx(db.WithPrimaryReads(ctx), func(txCtx context.Context) error {
		project, err := store.LockProject(txCtx, projectID)
		if err != nil {
			return err
		}
		if ownerID == 0 || project.OwnerUserID != ownerID {
			return ErrNotFound
		}
		if countSiteRefs != nil {
			refs, err := countSiteRefs(txCtx, projectID)
			if err != nil {
				return err
			}
			if refs > 0 {
				return ErrProjectInUse
			}
		}
		uploads, err := store.ListDistinctProjectUploadIDs(txCtx, projectID)
		if err != nil {
			return err
		}
		if _, err := store.ClearProjectTargets(txCtx, projectID); err != nil {
			return err
		}
		if err := store.DeleteProjectAndDeployments(txCtx, &project); err != nil {
			return err
		}
		for _, uploadID := range uploads {
			if _, err := upload.RemoveReservedUpload(txCtx, uploadID, upload.ReservedComputeDeploymentType); err != nil {
				return fmt.Errorf("remove compute package %d: %w", uploadID, err)
			}
		}
		removedUploads = uploads
		return nil
	})
	if err != nil {
		return err
	}
	for _, uploadID := range removedUploads {
		upload.InvalidateUploadMetaCache(ctx, uploadID)
	}
	listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
	return nil
}

// ListDeployments returns immutable deployment history and replica readiness records for projectID.
func ListDeployments(ctx context.Context, projectID, before uint, limit int) ([]DeploymentView, error) {
	rows, err := store.ListDeployments(ctx, projectID, before, limit)
	if err != nil {
		return nil, err
	}
	views := make([]DeploymentView, 0, len(rows))
	for _, row := range rows {
		views = append(views, deploymentViewFromStore(row))
	}
	return views, nil
}

// GetDeploymentView returns one deployment and its current replica records.
func GetDeploymentView(ctx context.Context, projectID, deploymentID uint) (DeploymentView, error) {
	row, err := store.GetDeploymentView(ctx, projectID, deploymentID)
	if err != nil {
		return DeploymentView{}, err
	}
	return deploymentViewFromStore(row), nil
}

// IngestDeployment validates, normalizes, and persists an immutable deployment package for projectID.
func IngestDeployment(ctx context.Context, projectID uint, userID uint64, source DeploymentSource) (Deployment, error) {
	ctx = db.WithPrimaryReads(ctx)
	project, err := store.GetProject(ctx, projectID)
	if err != nil {
		return Deployment{}, err
	}
	if project.OwnerUserID != userID {
		return Deployment{}, ErrNotFound
	}
	src, size, ref, err := source.artifact(ctx)
	if err != nil {
		return Deployment{}, err
	}
	src, size, err = normalizeDeploymentArtifact(src, size)
	if err != nil {
		return Deployment{}, err
	}
	manifest, err := computepackage.Inspect(src, size)
	if err != nil {
		return Deployment{}, fmt.Errorf("%w: %w", ErrInvalidPackage, err)
	}
	hash := sha256.New()
	actual, err := io.Copy(hash, io.NewSectionReader(src, 0, size))
	if err != nil || actual != size {
		return Deployment{}, ErrInvalidPackage
	}
	row := store.DeploymentRow{
		ProjectID:     projectID,
		Runtime:       manifest.Runtime,
		PackageSHA256: hex.EncodeToString(hash.Sum(nil)),
		PackageSize:   size,
		Source:        source.Kind,
		SourceRef:     ref,
	}
	result, err := upload.Ingest(ctx, upload.IngestRequest{
		UserID:             userID,
		Reader:             io.NewSectionReader(src, 0, size),
		Size:               size,
		Hash:               row.PackageSHA256,
		FileName:           "openflare-compute.zip",
		Extension:          "zip",
		MimeType:           "application/zip",
		Type:               upload.ReservedComputeDeploymentType,
		Policy:             upload.PolicyCreate,
		SkipExtensionCheck: true,
	})
	if err != nil {
		return Deployment{}, err
	}
	row.UploadID = result.Upload.ID
	err = store.CreateDeployment(ctx, &row, func(txCtx context.Context, uploadID uint64, expectedHash string, expectedSize int64) error {
		return upload.VerifyReservedUploadUsed(txCtx, uploadID, upload.ReservedComputeDeploymentType, expectedHash, expectedSize)
	})
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(db.WithoutTx(context.WithoutCancel(ctx)), packageCleanupTimeout)
		defer cancel()
		if cleanErr := removeUnattachedPackage(cleanupCtx, result.Upload.ID); cleanErr != nil {
			logger.ErrorF(cleanupCtx, "clean unattached compute package %d: %v", result.Upload.ID, cleanErr)
		}
		return Deployment{}, err
	}
	return deploymentFromStore(row), nil
}

func removeUnattachedPackage(ctx context.Context, uploadID uint64) error {
	removed := false
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		attached, err := store.HasDeploymentUpload(txCtx, uploadID)
		if err != nil || attached {
			return err
		}
		removed, err = upload.RemoveReservedUpload(txCtx, uploadID, upload.ReservedComputeDeploymentType)
		return err
	})
	if err == nil && removed {
		upload.InvalidateUploadMetaCache(ctx, uploadID)
	}
	return err
}

// DeployTarget records the desired package and optional node pin list in one execution region.
func DeployTarget(ctx context.Context, ownerID uint64, projectID uint, input DeployTargetInput) (Project, error) {
	var projectRow store.ProjectRow
	err := db.WithinTx(db.WithPrimaryReads(ctx), func(txCtx context.Context) error {
		var err error
		projectRow, err = store.LockProject(txCtx, projectID)
		if err != nil {
			return err
		}
		if ownerID == 0 || projectRow.OwnerUserID != ownerID {
			return ErrNotFound
		}
		if err := cpnode.LockRegionForReference(txCtx, ownerID, input.RegionID); err != nil {
			if errors.Is(err, cpnode.ErrRegionNotFound) {
				return ErrNotFound
			}
			return err
		}
		ok, err := store.HasUploadedDeployment(txCtx, projectID, input.DeploymentID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		projectRow.Targets, err = store.ListTargetsForProject(txCtx, projectID)
		if err != nil {
			return err
		}
		current := findTargetByRegion(projectRow.Targets, input.RegionID)
		executors, changed := computeTargetSelection(current, input.ExecutorNodeIDs)
		if current.DeploymentID == input.DeploymentID && !changed {
			return nil
		}
		if projectRow.IntentRevision != input.IntentRevision {
			return ErrIntentChanged
		}
		if input.ExecutorNodeIDs != nil && len(executors) != 0 {
			valid, err := cpnode.ValidateTargetExecutors(txCtx, ownerID, input.RegionID, executors)
			if err != nil {
				return err
			}
			if !valid {
				return ErrInvalidTargetNodes
			}
		}
		now := time.Now().UTC()
		if changed {
			drainUntil := now.Add(protocol.ComputeGrantTTL + DrainGraceWindow)
			if err := store.ReplaceTargetNodes(txCtx, projectID, input.RegionID, executors, now, drainUntil); err != nil {
				return err
			}
		}
		projectRow.IntentRevision++
		return store.SaveDeployedTarget(txCtx, &projectRow, input.RegionID, input.DeploymentID, current.DeploymentID, now)
	})
	if err != nil {
		return Project{}, err
	}
	listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
	return projectFromStore(projectRow), nil
}

// RevokeProject clears all regional targets and advances intent revision.
func RevokeProject(ctx context.Context, ownerID uint64, projectID uint, revision uint64) (Project, error) {
	row, err := store.RevokeProject(db.WithPrimaryReads(ctx), ownerID, projectID, revision)
	if err != nil {
		return Project{}, err
	}
	listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
	return projectFromStore(row), nil
}

// ChangeRuntime applies start, stop, or restart lifecycle changes across all project targets.
func ChangeRuntime(ctx context.Context, ownerID uint64, projectID uint, input RuntimeInput) (Project, error) {
	row, err := store.ChangeRuntime(db.WithPrimaryReads(ctx), ownerID, projectID, input.IntentRevision, input.Action)
	if err != nil {
		return Project{}, err
	}
	listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
	return projectFromStore(row), nil
}

// LockRegionForRoute acquires shared locks proving projectID's owner holds regionID in the active transaction.
func LockRegionForRoute(ctx context.Context, projectID, regionID uint) error {
	project, err := store.LockProjectShare(ctx, projectID)
	if err != nil {
		return err
	}
	if err := cpnode.LockRegionForReference(ctx, project.OwnerUserID, regionID); err != nil {
		if errors.Is(err, cpnode.ErrRegionNotFound) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

// ReconcileNodeTargets drains out-of-region replicas and assigns current regional targets for exec.
func ReconcileNodeTargets(ctx context.Context, exec ExecutorContext) error {
	if exec.ID == 0 || exec.OwnerUserID == 0 || exec.Engine != cpnode.EnginePingora || !exec.HasComputeExecutor ||
		(exec.NodeType != cpnode.EdgeNodeType && exec.NodeType != cpnode.ComputeNodeType) {
		return nil
	}
	nodeRegion, err := cpnode.GetExecutorRegion(ctx, exec.ID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	drainUntil := now.Add(protocol.ComputeGrantTTL + DrainGraceWindow)
	if err := store.DrainAndDeleteOutOfRegionReplicas(ctx, exec.ID, nodeRegion, now, drainUntil); err != nil {
		return err
	}
	targets, err := store.ListMissingTargetsForExecutor(ctx, exec.OwnerUserID, exec.ID, nodeRegion)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := assignExecutorTarget(ctx, exec, target); err != nil {
			return err
		}
	}
	return nil
}

func assignExecutorTarget(ctx context.Context, exec ExecutorContext, target store.TargetRow) error {
	return db.WithinTx(db.WithPrimaryReads(ctx), func(txCtx context.Context) error {
		project, err := store.LockProject(txCtx, target.ProjectID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		}
		if project.Stopped {
			return nil
		}
		curRegion, ok, err := cpnode.VerifyActiveExecutorRegion(txCtx, exec.ID, project.OwnerUserID, exec.AccessToken)
		if err != nil || !ok {
			return err
		}
		current, found, err := store.FindTargetForAssignment(txCtx, project.ID, curRegion, exec.ID)
		if err != nil || !found || current.Revision != target.Revision {
			return err
		}
		return store.UpsertAssignedReplica(txCtx, exec.ID, current)
	})
}

// ListAssignments returns current assigned or draining deployments for an authenticated executor.
func ListAssignments(ctx context.Context, exec ExecutorContext) ([]Assignment, error) {
	nodeRegion, ok, err := cpnode.VerifyActiveExecutorRegion(ctx, exec.ID, exec.OwnerUserID, exec.AccessToken)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []Assignment{}, nil
	}
	rows, err := store.ListAssignments(ctx, exec.OwnerUserID, exec.ID, nodeRegion, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	assignments := make([]Assignment, 0, len(rows))
	for _, row := range rows {
		assignments = append(assignments, assignmentFromStore(row))
	}
	return assignments, nil
}

// ClaimPreparation fences previous executor attempts and issues a monotonically increasing attempt counter.
func ClaimPreparation(ctx context.Context, exec ExecutorContext, projectID, deploymentID uint, revision, previousAttempt uint64) (uint64, error) {
	var nextAttempt uint64
	err := db.WithinTx(db.WithPrimaryReads(ctx), func(txCtx context.Context) error {
		project, err := store.LockProject(txCtx, projectID)
		if err != nil {
			return err
		}
		nodeRegion, ok, err := cpnode.VerifyActiveExecutorRegion(txCtx, exec.ID, project.OwnerUserID, exec.AccessToken)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		assignment, err := store.GetAssignment(txCtx, project.OwnerUserID, exec.ID, nodeRegion, projectID, deploymentID, revision, time.Now().UTC())
		if err != nil {
			return err
		}
		if previousAttempt != assignment.Attempt {
			return ErrAttemptChanged
		}
		nextAttempt = assignment.Attempt + 1
		return store.UpdateClaimedAttempt(txCtx, deploymentID, exec.ID, nextAttempt)
	})
	return nextAttempt, err
}

// ReportReadiness updates a replica's readiness lease and promotes serving target deployments.
func ReportReadiness(ctx context.Context, exec ExecutorContext, projectID, deploymentID uint, revision, attempt, sequence uint64, ready bool) error {
	var until *time.Time
	now := time.Now().UTC()
	if ready {
		expiry := now.Add(readinessLease)
		until = &expiry
	}
	return db.WithinTx(db.WithPrimaryReads(ctx), func(txCtx context.Context) error {
		project, err := store.LockProject(txCtx, projectID)
		if err != nil {
			return err
		}
		nodeRegion, ok, err := cpnode.VerifyActiveExecutorRegion(txCtx, exec.ID, project.OwnerUserID, exec.AccessToken)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		assignment, err := store.GetAssignment(txCtx, project.OwnerUserID, exec.ID, nodeRegion, projectID, deploymentID, revision, now)
		if err != nil {
			return err
		}
		if attempt == 0 || attempt != assignment.Attempt {
			return ErrAttemptChanged
		}
		promote := until != nil && assignment.Target && !assignment.Active
		return store.SetReplicaReadiness(txCtx, projectID, deploymentID, exec.ID, sequence, until, promote, now)
	})
}

// OpenDeploymentPackage authorizes exec for projectID/deploymentID/revision and opens its stored package.
func OpenDeploymentPackage(ctx context.Context, exec ExecutorContext, projectID, deploymentID uint, revision uint64) (upload.OpenedUploadObject, error) {
	nodeRegion, ok, err := cpnode.VerifyActiveExecutorRegion(ctx, exec.ID, exec.OwnerUserID, exec.AccessToken)
	if err != nil {
		return upload.OpenedUploadObject{}, err
	}
	if !ok {
		return upload.OpenedUploadObject{}, ErrNotFound
	}
	assignment, err := store.GetAssignment(ctx, exec.OwnerUserID, exec.ID, nodeRegion, projectID, deploymentID, revision, time.Now().UTC())
	if err != nil {
		return upload.OpenedUploadObject{}, err
	}
	opened, err := upload.OpenStoredUpload(db.WithPrimaryReads(ctx), assignment.UploadID)
	if err != nil {
		return upload.OpenedUploadObject{}, fmt.Errorf("open compute storage object: %w", err)
	}
	if opened.Upload.Type != upload.ReservedComputeDeploymentType ||
		opened.Upload.Hash != assignment.PackageSHA256 ||
		opened.Upload.FileSize != assignment.PackageSize ||
		(opened.ContentLength >= 0 && opened.ContentLength != assignment.PackageSize) {
		_ = opened.Body.Close()
		return upload.OpenedUploadObject{}, errors.New("stored compute package metadata does not match deployment")
	}
	opened.ContentLength = assignment.PackageSize
	return opened, nil
}

// ListMetricProjects maps executor deployment IDs to their Compute project IDs.
func ListMetricProjects(ctx context.Context, executorID uint, deploymentIDs []uint) (map[uint]uint, error) {
	return store.ComputeMetricProjects(ctx, executorID, deploymentIDs)
}

// ListRoutingSnapshot returns targets and ready serving replicas in project and region order.
// Replicas within a region are ordered by executor ID.
func ListRoutingSnapshot(ctx context.Context, ownerID uint64, now time.Time) (RoutingSnapshot, error) {
	targetRows, err := store.ListRoutingTargets(ctx, ownerID)
	if err != nil {
		return RoutingSnapshot{}, err
	}
	replicaRows, err := store.ListServingReplicas(ctx, ownerID, now)
	if err != nil {
		return RoutingSnapshot{}, err
	}
	targets := make([]TargetRelease, len(targetRows))
	for i, row := range targetRows {
		targets[i] = TargetRelease(row)
	}
	replicas := make([]ServingReplica, len(replicaRows))
	for i, row := range replicaRows {
		replicas[i] = ServingReplica(row)
	}
	return RoutingSnapshot{Targets: targets, Replicas: replicas}, nil
}

// ListObsoletePackages lists targeted deployments eligible for package storage cleanup.
func ListObsoletePackages(ctx context.Context, now, cutoff time.Time, after uint, limit int) ([]ObsoletePackageRef, error) {
	rows, err := store.ListObsoletePackages(ctx, now, cutoff, after, limit)
	if err != nil {
		return nil, err
	}
	refs := make([]ObsoletePackageRef, 0, len(rows))
	for _, row := range rows {
		refs = append(refs, ObsoletePackageRef{
			DeploymentID: row.ID,
			ProjectID:    row.ProjectID,
		})
	}
	return refs, nil
}

// RetireObsoletePackage clears deployment's upload reference and soft-deletes its reserved upload inside one transaction.
func RetireObsoletePackage(ctx context.Context, projectID, deploymentID uint, now, cutoff time.Time) (uint64, bool, error) {
	var uploadID uint64
	var removed bool
	err := db.WithinTx(db.WithPrimaryReads(ctx), func(txCtx context.Context) error {
		var err error
		uploadID, err = store.DetachObsoletePackage(txCtx, projectID, deploymentID, now, cutoff)
		if err != nil || uploadID == 0 {
			return err
		}
		used, err := store.HasDeploymentUpload(txCtx, uploadID)
		if err != nil || used {
			return err
		}
		removed, err = upload.RemoveReservedUpload(txCtx, uploadID, upload.ReservedComputeDeploymentType)
		return err
	})
	return uploadID, removed, err
}

func validateProjectName(name string) (string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" || utf8.RuneCountInString(clean) > MaxProjectNameLen || strings.IndexFunc(clean, unicode.IsControl) >= 0 {
		return "", ErrInvalidName
	}
	return clean, nil
}

func findTargetByRegion(targets []store.TargetRow, regionID uint) store.TargetRow {
	for _, target := range targets {
		if target.RegionID == regionID {
			return target
		}
	}
	return store.TargetRow{}
}

func computeTargetSelection(current store.TargetRow, requested *[]uint) ([]uint, bool) {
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
