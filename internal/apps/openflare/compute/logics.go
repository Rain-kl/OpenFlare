// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package compute manages immutable function deployments and release intent.
package compute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	readinessLease        = 30 * time.Second
	packageCleanupTimeout = 5 * time.Second
)

var (
	errInvalidName      = errors.New("invalidComputeProjectName")
	errInvalidPackage   = errors.New("invalidComputePackage")
	errInvalidNode      = errors.New("invalidComputeExecutorNode")
	errInvalidPlacement = errors.New("invalidComputePlacement")
)

func createProject(ctx context.Context, ownerID uint64, name string) (model.ComputeProject, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 128 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return model.ComputeProject{}, errInvalidName
	}
	project := model.ComputeProject{Name: name, OwnerUserID: ownerID}
	err := repository.CreateComputeProject(ctx, &project)
	return project, err
}

func ingestDeployment(ctx context.Context, projectID, executorID uint, placement *model.ComputePlacement, userID uint64, source deploymentSource) (model.ComputeDeployment, error) {
	ctx = db.WithPrimaryReads(ctx)
	project, err := repository.GetComputeProject(ctx, projectID)
	if err != nil {
		return model.ComputeDeployment{}, err
	}
	if project.OwnerUserID != userID {
		return model.ComputeDeployment{}, gorm.ErrRecordNotFound
	}
	if executorID != 0 {
		if err := validateFixedExecutor(ctx, project.OwnerUserID, executorID); err != nil {
			return model.ComputeDeployment{}, err
		}
	}
	src, size, ref, err := source.artifact(ctx)
	if err != nil {
		return model.ComputeDeployment{}, err
	}
	src, size, err = normalizeDeploymentArtifact(src, size)
	if err != nil {
		return model.ComputeDeployment{}, err
	}
	manifest, err := computepackage.Inspect(src, size)
	if err != nil {
		return model.ComputeDeployment{}, fmt.Errorf("%w: %w", errInvalidPackage, err)
	}
	hash := sha256.New()
	actual, err := io.Copy(hash, io.NewSectionReader(src, 0, size))
	if err != nil || actual != size {
		return model.ComputeDeployment{}, errInvalidPackage
	}
	deployment := model.ComputeDeployment{
		ProjectID: projectID, ExecutorNodeID: executorID, Placement: placement, Runtime: manifest.Runtime,
		PackageSHA256: hex.EncodeToString(hash.Sum(nil)), PackageSize: size, Source: source.Kind, SourceRef: ref,
	}
	result, err := upload.Ingest(ctx, upload.IngestRequest{
		UserID: userID, Reader: io.NewSectionReader(src, 0, size), Size: size, Hash: deployment.PackageSHA256,
		FileName: "openflare-compute.zip", Extension: "zip", MimeType: "application/zip",
		Type: upload.ReservedComputeDeploymentType, Policy: upload.PolicyCreate, SkipExtensionCheck: true,
	})
	if err != nil {
		return model.ComputeDeployment{}, err
	}
	deployment.UploadID = result.Upload.ID
	if err := repository.CreateComputeDeployment(ctx, &deployment, upload.ReservedComputeDeploymentType); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), packageCleanupTimeout)
		defer cancel()
		if cleanupErr := removeUnattachedPackage(cleanupCtx, result.Upload.ID); cleanupErr != nil {
			logger.ErrorF(cleanupCtx, "clean unattached compute package %d: %v", result.Upload.ID, cleanupErr)
		}
		return model.ComputeDeployment{}, err
	}
	return deployment, nil
}

func validateFixedExecutor(ctx context.Context, ownerID uint64, id uint) error {
	node, err := repository.GetOpenFlareNodeByID(ctx, id)
	if err != nil {
		return err
	}
	if node.OwnerUserID != ownerID || (node.NodeType != "edge_node" && node.NodeType != model.OpenFlareComputeNodeType) ||
		node.Engine != "pingora" || node.IsQuarantined() {
		return errInvalidNode
	}
	return nil
}

func removeUnattachedPackage(ctx context.Context, uploadID uint64) error {
	err := repository.RunInTransaction(ctx, func(tx *gorm.DB) error {
		stored, err := repository.GetUploadByIDForUpdateTx(tx, uploadID)
		if err != nil {
			return err
		}
		if stored.Type != upload.ReservedComputeDeploymentType {
			return errors.New("unattached compute upload has unexpected type")
		}
		attached, err := repository.HasComputeDeploymentUploadTx(tx, uploadID)
		if err != nil {
			return err
		}
		if attached {
			return nil
		}
		_, err = upload.RemoveLockedTx(tx, &stored)
		return err
	})
	if err == nil {
		upload.InvalidateUploadMetaCache(ctx, uploadID)
	}
	return err
}

func changeRelease(ctx context.Context, projectID uint, deploymentID uint, revision uint64, action string) (model.ComputeProject, error) {
	var result model.ComputeProject
	var err error
	switch action {
	case "prepare":
		result, err = repository.PrepareComputeDeployment(ctx, projectID, deploymentID, revision)
	case "activate":
		result, err = repository.ActivateComputeDeployment(ctx, projectID, deploymentID, revision)
	case "revoke":
		result, err = repository.RevokeComputeProject(ctx, projectID, revision)
	}
	if err == nil {
		websocket.NotifyAgentConfigChanged(ctx)
	}
	return result, err
}

func deployTarget(ctx context.Context, ownerID uint64, projectID, deploymentID, regionID uint, revision uint64) (model.ComputeProject, error) {
	project, err := repository.DeployComputeTarget(ctx, ownerID, projectID, deploymentID, regionID, revision)
	if err == nil {
		websocket.NotifyAgentConfigChanged(ctx)
	}
	return project, err
}

// OpenDeploymentPackage authorizes the exact node, project, and preparation revision.
func OpenDeploymentPackage(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision uint64) (upload.OpenedUploadObject, error) {
	assignment, err := repository.GetComputeAssignment(ctx, node, projectID, deploymentID, revision)
	if err != nil {
		return upload.OpenedUploadObject{}, err
	}
	opened, err := upload.OpenStoredUpload(db.WithPrimaryReads(ctx), assignment.UploadID)
	if err != nil {
		return upload.OpenedUploadObject{}, fmt.Errorf("open compute storage object: %v", err)
	}
	if opened.Upload.Type != upload.ReservedComputeDeploymentType || opened.Upload.Hash != assignment.PackageSHA256 ||
		opened.Upload.FileSize != assignment.PackageSize || (opened.ContentLength >= 0 && opened.ContentLength != assignment.PackageSize) {
		_ = opened.Body.Close()
		return upload.OpenedUploadObject{}, errors.New("stored compute package metadata does not match deployment")
	}
	opened.ContentLength = assignment.PackageSize
	return opened, nil
}

// ReportReadiness accepts leases only from the current executor attempt.
func ReportReadiness(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, revision, attempt, sequence uint64, ready bool) error {
	var until *time.Time
	if ready {
		expiry := time.Now().UTC().Add(readinessLease)
		until = &expiry
	}
	return repository.SetComputeReadiness(ctx, node, projectID, deploymentID, revision, attempt, sequence, until)
}
