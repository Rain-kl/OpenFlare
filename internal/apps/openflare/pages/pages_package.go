// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pages

import (
	"context"
	"fmt"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/pagesarchive"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GetDeploymentPackageHash returns the upload SHA-256 hash of the deployment package.
// Prefer GetProjectLatestPackageHash for Agent latest-pointer pulls.
func GetDeploymentPackageHash(ctx context.Context, deploymentID uint) (string, error) {
	deployment, err := repository.GetPagesDeploymentByID(ctx, deploymentID)
	if err != nil {
		return "", err
	}
	if err = ensureDeploymentInActiveSnapshot(ctx, deployment.ID); err != nil {
		return "", err
	}
	return deploymentPackageHash(ctx, deployment)
}

// GetProjectLatestPackageHash returns the package hash of a project's active deployment.
// This is the Agent "latest" pointer: callers pass project_id only.
func GetProjectLatestPackageHash(ctx context.Context, projectID uint) (uint, string, error) {
	deployment, err := resolveProjectActiveDeploymentForAgent(ctx, projectID)
	if err != nil {
		return 0, "", err
	}
	hash, err := deploymentPackageHash(ctx, deployment)
	if err != nil {
		return 0, "", err
	}
	return deployment.ID, hash, nil
}

// OpenDeploymentPackage opens the deployment artifact from the upload storage framework.
func OpenDeploymentPackage(ctx context.Context, deploymentID uint) (DeploymentPackage, error) {
	deployment, err := repository.GetPagesDeploymentByID(ctx, deploymentID)
	if err != nil {
		return DeploymentPackage{}, err
	}
	if err = ensureDeploymentInActiveSnapshot(ctx, deployment.ID); err != nil {
		return DeploymentPackage{}, err
	}
	if deployment.UploadID == 0 {
		if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
			return DeploymentPackage{}, err
		}
	}
	return openDeploymentPackageFromUpload(ctx, deployment.UploadID, deployment.ID)
}

// OpenProjectLatestPackage opens the currently active deployment package for a project.
func OpenProjectLatestPackage(ctx context.Context, projectID uint) (DeploymentPackage, error) {
	deployment, err := resolveProjectActiveDeploymentForAgent(ctx, projectID)
	if err != nil {
		return DeploymentPackage{}, err
	}
	if deployment.UploadID == 0 {
		if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
			return DeploymentPackage{}, err
		}
	}
	return openDeploymentPackageFromUpload(ctx, deployment.UploadID, deployment.ID)
}

func resolveProjectActiveDeploymentForAgent(ctx context.Context, projectID uint) (*model.PagesDeployment, error) {
	_, deployment, err := resolvePagesRelease(ctx, projectID)
	return deployment, err
}

func resolvePagesRelease(ctx context.Context, projectID uint) (*model.PagesProject, *model.PagesDeployment, error) {
	if projectID == 0 {
		return nil, nil, newNotFoundError(errPagesProjectNotFound)
	}
	project, err := repository.GetPagesProjectByID(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	if !project.Enabled {
		return nil, nil, newValidationError(errPagesPackageNotInActiveConfig)
	}
	if project.ActiveDeploymentID == nil || *project.ActiveDeploymentID == 0 {
		return nil, nil, newValidationError(errPagesPackageNotInActiveConfig)
	}
	if err := ensureProjectInActiveConfig(ctx, project.ID); err != nil {
		return nil, nil, err
	}
	deployment, err := repository.GetPagesDeploymentByID(ctx, *project.ActiveDeploymentID)
	if err != nil {
		return nil, nil, err
	}
	if deployment.ProjectID != project.ID {
		return nil, nil, newValidationError(errPagesDeploymentMismatch)
	}
	return project, deployment, nil
}

func deploymentPackageHash(ctx context.Context, deployment *model.PagesDeployment) (string, error) {
	if deployment == nil {
		return "", newNotFoundError(errPagesDeploymentNotFound)
	}
	if deployment.UploadID == 0 {
		if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
			return "", err
		}
		reloaded, err := repository.GetPagesDeploymentByID(ctx, deployment.ID)
		if err != nil {
			return "", err
		}
		deployment = reloaded
	}
	if deployment.UploadID == 0 {
		hash := strings.TrimSpace(deployment.Checksum)
		if hash == "" {
			return "", newValidationError(errPagesDeploymentHashMissing)
		}
		return hash, nil
	}
	uploadRecord, err := upload.GetActiveUpload(ctx, deployment.UploadID)
	if err != nil {
		return "", fmt.Errorf("pages deployment archive was not found: %w", err)
	}
	hash := strings.TrimSpace(uploadRecord.Hash)
	if hash == "" {
		hash = strings.TrimSpace(deployment.Checksum)
	}
	if hash == "" {
		return "", newValidationError(errPagesDeploymentHashMissing)
	}
	return hash, nil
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

func ensureDeploymentUploadRecord(ctx context.Context, deployment *model.PagesDeployment) error {
	if deployment == nil {
		return newNotFoundError(errPagesDeploymentNotFound)
	}
	if deployment.UploadID > 0 {
		return nil
	}
	project, err := repository.GetPagesProjectByID(ctx, deployment.ProjectID)
	if err != nil {
		return err
	}
	if _, err := hydrateLegacyDeploymentUpload(ctx, deployment, project); err != nil {
		return err
	}
	return nil
}

func hydrateLegacyDeploymentUpload(
	ctx context.Context,
	deployment *model.PagesDeployment,
	project *model.PagesProject,
) (*model.Upload, error) {
	if deployment == nil || project == nil {
		return nil, newNotFoundError(errPagesDeploymentNotFound)
	}
	if deployment.UploadID > 0 {
		uploadRecord, err := upload.GetActiveUpload(ctx, deployment.UploadID)
		if err == nil {
			return &uploadRecord, nil
		}
	}

	artifactPath, _, err := upload.ResolveLocalFile(ctx, upload.LocalFileCandidateRequest{
		StoredPath:    deployment.ArtifactPath,
		RelativePaths: pagesLegacyRelativeCandidates(project, deployment),
	})
	if err != nil {
		return nil, fmt.Errorf("pages deployment archive was not found: %w", err)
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
		return nil, err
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
		return nil, err
	}
	winner, err := upload.GetActiveUpload(ctx, winnerUploadID)
	if err != nil {
		return nil, err
	}
	deployment.UploadID = winnerUploadID
	deployment.ArtifactPath = ""
	return &winner, nil
}

func attachLegacyDeploymentUpload(
	ctx context.Context,
	projectID uint,
	deploymentID uint,
	uploadID uint64,
) (uint64, error) {
	winnerUploadID := uint64(0)
	err := repository.WithPagesTx(ctx, func(tx *gorm.DB) error {
		var err error
		winnerUploadID, err = attachLegacyDeploymentUploadTx(tx, projectID, deploymentID, uploadID)
		return err
	})
	return winnerUploadID, err
}

func attachLegacyDeploymentUploadTx(
	tx *gorm.DB,
	projectID uint,
	deploymentID uint,
	uploadID uint64,
) (uint64, error) {
	var lockedProject model.PagesProject
	if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&lockedProject, projectID).Error; err != nil {
		return 0, err
	}
	var lockedDeployment model.PagesDeployment
	if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&lockedDeployment, deploymentID).Error; err != nil {
		return 0, err
	}
	if lockedDeployment.ProjectID != lockedProject.ID {
		return 0, newValidationError(errPagesDeploymentMismatch)
	}
	if lockedDeployment.UploadID != 0 {
		return lockedDeployment.UploadID, nil
	}

	var uploadRecord model.Upload
	if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).
		Where("id = ?", uploadID).
		First(&uploadRecord).Error; err != nil {
		return 0, err
	}
	if uploadRecord.Status != model.UploadStatusUsed || uploadRecord.Type != upload.ReservedPagesDeploymentType {
		return 0, newNotFoundError(errPagesPackageUploadMissing)
	}
	result := tx.Model(&model.PagesDeployment{}).
		Where("id = ? AND project_id = ? AND upload_id = 0", lockedDeployment.ID, lockedProject.ID).
		Updates(map[string]any{
			"upload_id":     uploadRecord.ID,
			"artifact_path": "",
		})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, newNotFoundError(errPagesPackageUploadMissing)
	}
	return uploadRecord.ID, nil
}
