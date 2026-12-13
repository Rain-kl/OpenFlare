// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/openflare/pagesarchive"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// OpenProjectLatestPackage opens the currently active deployment package for a project.
func OpenProjectLatestPackage(ctx context.Context, readSnapshot ActiveSnapshotReader, projectID uint) (DeploymentPackage, error) {
	deployment, err := resolveDownloadDeployment(ctx, readSnapshot, projectID)
	if err != nil {
		return DeploymentPackage{}, err
	}
	return openDeploymentPackageFromUpload(ctx, deployment.UploadID, deployment.ID)
}

func resolveDownloadDeployment(ctx context.Context, readSnapshot ActiveSnapshotReader, projectID uint) (*store.PagesDeployment, error) {
	_, deployment, err := resolvePagesRelease(ctx, readSnapshot, projectID)
	if err != nil {
		return nil, err
	}
	if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
		return nil, err
	}
	return deployment, nil
}

func resolvePagesRelease(ctx context.Context, readSnapshot ActiveSnapshotReader, projectID uint) (*store.PagesProject, *store.PagesDeployment, error) {
	if projectID == 0 {
		return nil, nil, newNotFoundError(errPagesProjectNotFound)
	}
	project, err := store.GetPagesProjectByID(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	if !project.Enabled {
		return nil, nil, newValidationError(errPagesPackageNotInActiveConfig)
	}
	if project.ActiveDeploymentID == nil || *project.ActiveDeploymentID == 0 {
		return nil, nil, newValidationError(errPagesPackageNotInActiveConfig)
	}
	if err := ensureProjectInActiveConfig(ctx, readSnapshot, project.ID); err != nil {
		return nil, nil, err
	}
	deployment, err := store.GetPagesDeploymentByID(ctx, *project.ActiveDeploymentID)
	if err != nil {
		return nil, nil, err
	}
	if deployment.ProjectID != project.ID {
		return nil, nil, newValidationError(errPagesDeploymentMismatch)
	}
	return project, deployment, nil
}

func openDeploymentPackageFromUpload(ctx context.Context, uploadID uint64, deploymentID uint) (DeploymentPackage, error) {
	opened, err := upload.OpenStoredUpload(ctx, uploadID)
	if err != nil {
		return DeploymentPackage{}, fmt.Errorf("pages deployment archive was not found: %w", err)
	}
	return deploymentPackageFromObject(opened, deploymentID), nil
}

func deploymentPackageFromObject(opened upload.OpenedUploadObject, deploymentID uint) DeploymentPackage {
	contentType := opened.ContentType
	if contentType == "" {
		contentType = opened.Upload.MimeType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	fileName := packageDownloadName(deploymentID, opened.Upload.FileName, contentType)
	return DeploymentPackage{
		FileName:      fileName,
		ContentType:   contentType,
		ContentLength: opened.ContentLength,
		Body:          opened.Body,
	}
}

func ensureDeploymentUploadRecord(ctx context.Context, deployment *store.PagesDeployment) error {
	if deployment == nil {
		return newNotFoundError(errPagesDeploymentNotFound)
	}
	if deployment.UploadID > 0 {
		return nil
	}
	project, err := store.GetPagesProjectByID(ctx, deployment.ProjectID)
	if err != nil {
		return err
	}

	artifactPath, _, err := upload.ResolveLocalFile(ctx, upload.LocalFileCandidateRequest{
		StoredPath:    deployment.ArtifactPath,
		RelativePaths: pagesLegacyRelativeCandidates(project, deployment),
	})
	if err != nil {
		return fmt.Errorf("pages deployment archive was not found: %w", err)
	}

	ingestResult, err := ingestPagesDeploymentPackage(
		ctx,
		artifactPath,
		deployment.Checksum,
		project.ID,
		fmt.Sprintf("pages-deployment-%d.zip", deployment.ID),
		pagesarchive.FormatZip,
	)
	if err != nil {
		return err
	}
	winnerUploadID, err := attachLegacyDeploymentUpload(
		ctx,
		project.ID,
		deployment.ID,
		ingestResult.Upload.ID,
	)
	if ingestResult.Created && (err != nil || winnerUploadID != ingestResult.Upload.ID) {
		if removeErr := removePagesUploadIfUnreferenced(ctx, project.ID, ingestResult.Upload.ID); removeErr != nil {
			logger.ErrorF(ctx,
				"[Pages] compensate legacy deployment upload failed: project_id=%d upload_id=%d error=%v",
				project.ID, ingestResult.Upload.ID, removeErr,
			)
		}
	}
	if err != nil {
		return err
	}
	if _, err := upload.GetActiveUpload(ctx, winnerUploadID); err != nil {
		return err
	}
	deployment.UploadID = winnerUploadID
	deployment.ArtifactPath = ""
	return nil
}

func attachLegacyDeploymentUpload(
	ctx context.Context,
	projectID uint,
	deploymentID uint,
	uploadID uint64,
) (uint64, error) {
	winnerUploadID := uint64(0)
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		var err error
		winnerUploadID, err = attachLegacyDeploymentUploadTx(txCtx, projectID, deploymentID, uploadID)
		return err
	})
	return winnerUploadID, err
}

func attachLegacyDeploymentUploadTx(
	txCtx context.Context,
	projectID uint,
	deploymentID uint,
	uploadID uint64,
) (uint64, error) {
	lockedProject, err := store.LockPagesProjectByIDTx(txCtx, projectID)
	if err != nil {
		return 0, err
	}
	lockedDeployment, err := store.LockDeployment(txCtx, deploymentID)
	if err != nil {
		return 0, err
	}
	if lockedDeployment.ProjectID != lockedProject.ID {
		return 0, newValidationError(errPagesDeploymentMismatch)
	}
	if lockedDeployment.UploadID != 0 {
		return lockedDeployment.UploadID, nil
	}

	if err := lockUsedPagesUpload(txCtx, uploadID); err != nil {
		return 0, err
	}
	attached, err := store.AttachLegacyUpload(txCtx, projectID, deploymentID, uploadID)
	if err != nil {
		return 0, err
	}
	if !attached {
		return 0, newNotFoundError(errPagesPackageUploadMissing)
	}
	return uploadID, nil
}
