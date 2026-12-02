// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pages

import (
	"context"
	"fmt"
	"mime/multipart"
	"os"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/pagesarchive"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ListProjectDeployments 列出项目的全部部署。
func ListProjectDeployments(ctx context.Context, projectID uint) ([]DeploymentView, error) {
	if _, err := repository.GetPagesProjectByID(ctx, projectID); err != nil {
		return nil, err
	}
	deployments, err := repository.ListPagesDeployments(ctx, projectID)
	if err != nil {
		return nil, err
	}
	views := make([]DeploymentView, 0, len(deployments))
	for _, deployment := range deployments {
		views = append(views, buildDeploymentView(&deployment))
	}
	return views, nil
}

// ListDeploymentFiles 列出部署文件清单。
func ListDeploymentFiles(ctx context.Context, deploymentID uint) ([]DeploymentFileView, error) {
	if _, err := repository.GetPagesDeploymentByID(ctx, deploymentID); err != nil {
		return nil, err
	}
	files, err := repository.ListPagesDeploymentFiles(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	views := make([]DeploymentFileView, 0, len(files))
	for _, file := range files {
		views = append(views, DeploymentFileView{
			ID:           file.ID,
			DeploymentID: file.DeploymentID,
			Path:         file.Path,
			Size:         file.Size,
			Checksum:     file.Checksum,
			CreatedAt:    file.CreatedAt,
		})
	}
	return views, nil
}

// UploadDeployment 上传 Pages 部署包（本地 multipart 文件）。
func UploadDeployment(ctx context.Context, projectID uint, fileHeader *multipart.FileHeader, createdBy string) (*DeploymentView, error) {
	project, err := repository.GetPagesProjectByID(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if fileHeader == nil {
		return nil, newNotFoundError(errPagesPackageMissing)
	}
	limits := resolvePagesLimits(ctx)
	tempPath, checksum, _, format, err := persistPagesUploadTemp(fileHeader, limits.PackageBytes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tempPath) }()
	return createDeploymentFromTempPackage(
		ctx,
		project,
		tempPath,
		checksum,
		format,
		fileHeader.Filename,
		createdBy,
		"manual_upload",
		"manual_upload",
		limits,
	)
}

// UploadDeploymentFromURL downloads a package from url and creates a deployment.
func UploadDeploymentFromURL(ctx context.Context, projectID uint, rawURL string, createdBy string) (*DeploymentView, error) {
	project, err := repository.GetPagesProjectByID(ctx, projectID)
	if err != nil {
		return nil, err
	}
	limits := resolvePagesLimits(ctx)
	tempPath, checksum, _, format, fileName, err := downloadPagesPackageFromURL(ctx, rawURL, limits.PackageBytes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tempPath) }()
	return createDeploymentFromTempPackage(
		ctx,
		project,
		tempPath,
		checksum,
		format,
		fileName,
		createdBy,
		"manual_url",
		"manual_url",
		limits,
	)
}

func createDeploymentFromTempPackage(
	ctx context.Context,
	project *model.PagesProject,
	tempPath string,
	checksum string,
	format pagesarchive.Format,
	fileName string,
	createdBy string,
	sourceType string,
	triggerType string,
	limits pagesLimits,
) (*DeploymentView, error) {
	if project == nil {
		return nil, newNotFoundError(errPagesProjectNotFound)
	}
	rootDir, err := validateAndNormalizePagesRootDir(project.RootDir)
	if err != nil {
		return nil, err
	}
	entryFile, err := validateAndNormalizePagesEntryFile(project.EntryFile)
	if err != nil {
		return nil, err
	}
	manifest, err := inspectPagesPackage(tempPath, format, rootDir, entryFile, limits)
	if err != nil {
		return nil, err
	}
	ingestResult, err := ingestPagesDeploymentPackage(
		ctx,
		tempPath,
		checksum,
		project.ID,
		fileName,
		format,
	)
	if err != nil {
		return nil, err
	}
	ingestCommitted := false
	defer func() {
		if !ingestCommitted && ingestResult.Created {
			if removeErr := removePagesUploadIfUnreferenced(ctx, project.ID, ingestResult.Upload.ID); removeErr != nil {
				logger.ErrorF(ctx,
					"[Pages] compensate deployment upload failed: project_id=%d upload_id=%d error=%v",
					project.ID, ingestResult.Upload.ID, removeErr,
				)
			}
		}
	}()
	deployment := &model.PagesDeployment{}
	err = repository.WithPagesTx(ctx, func(tx *gorm.DB) error {
		var lockedProject model.PagesProject
		if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&lockedProject, project.ID).Error; err != nil {
			return err
		}
		var uploadRecord model.Upload
		if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).
			Where("id = ?", ingestResult.Upload.ID).
			First(&uploadRecord).Error; err != nil {
			return newNotFoundError(errPagesPackageUploadMissing)
		}
		if uploadRecord.Status != model.UploadStatusUsed || uploadRecord.Type != upload.ReservedPagesDeploymentType {
			return newNotFoundError(errPagesPackageUploadMissing)
		}
		var maxNumber int
		if err := tx.Model(&model.PagesDeployment{}).
			Where("project_id = ?", project.ID).
			Select("COALESCE(MAX(deployment_number), 0)").
			Scan(&maxNumber).Error; err != nil {
			return err
		}
		deployment = &model.PagesDeployment{
			ProjectID:        project.ID,
			DeploymentNumber: maxNumber + 1,
			Checksum:         checksum,
			Status:           model.PagesDeploymentStatusUploaded,
			UploadID:         ingestResult.Upload.ID,
			FileCount:        manifest.FileCount,
			TotalSize:        manifest.TotalSize,
			CreatedBy:        strings.TrimSpace(createdBy),
			SourceType:       sourceType,
			SourceLabel:      safeRemoteSourceLabel(fileName),
			TriggerType:      triggerType,
		}
		if err := tx.Create(deployment).Error; err != nil {
			return err
		}
		for index := range manifest.Files {
			manifest.Files[index].DeploymentID = deployment.ID
		}
		if len(manifest.Files) > 0 {
			if err := tx.Create(&manifest.Files).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	ingestCommitted = true

	if pruneErr := pruneProjectDeploymentHistory(ctx, project.ID, limits.HistoryCount, deployment.ID); pruneErr != nil {
		logger.ErrorF(ctx,
			"[Pages] prune deployment history failed: project_id=%d keep=%d error=%v",
			project.ID, limits.HistoryCount, pruneErr,
		)
	}

	view := buildDeploymentView(deployment)
	return &view, nil
}

// pruneProjectDeploymentHistory enforces the retention policy for one project.
//
// Policy (keepCount > 0):
//   - At most keepCount deployment rows remain for the project.
//   - The current active deployment is always retained (if any).
//   - Remaining slots are filled by newest deployments first (id desc).
//   - All other non-kept deployments are deleted with their file lists and artifacts.
//
// keepCount <= 0 means unlimited history.
//
// Concurrency: DB row deletes run in a single transaction after a consistent read
// of project + deployments. Concurrent uploads may briefly exceed keepCount; the
// next successful prune brings the project back within the limit (eventual).
func pruneProjectDeploymentHistory(ctx context.Context, projectID uint, keepCount int, preserveCandidateID uint) error {
	if keepCount <= 0 {
		return nil
	}

	// Two passes: first pass after upload, second pass heals a concurrent race
	// that inserted another deployment between our list and delete.
	var lastErr error
	for range 2 {
		deleted, err := pruneProjectDeploymentHistoryOnce(ctx, projectID, keepCount, preserveCandidateID)
		if err != nil {
			lastErr = err
			break
		}
		if deleted == 0 {
			break
		}
	}
	return lastErr
}

// pruneProjectDeploymentHistoryOnce performs one list → select → delete cycle.
// Returns the number of deployments deleted from the database.
func pruneProjectDeploymentHistoryOnce(ctx context.Context, projectID uint, keepCount int, preserveCandidateID uint) (int, error) {
	var deletedDeployments []model.PagesDeployment
	err := repository.WithPagesTx(ctx, func(tx *gorm.DB) error {
		var project model.PagesProject
		if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&project, projectID).Error; err != nil {
			return fmt.Errorf("load pages project: %w", err)
		}
		var deployments []model.PagesDeployment
		if err := tx.Where("project_id = ?", projectID).Order("id desc").Find(&deployments).Error; err != nil {
			return fmt.Errorf("list pages deployments: %w", err)
		}
		var activeID uint
		if project.ActiveDeploymentID != nil {
			activeID = *project.ActiveDeploymentID
		}
		// Preserve mode is signaled by a non-zero candidate ID, but the lock-time
		// newest non-active deployment wins. This prevents concurrent upload A/B
		// prune passes from deleting each other's newer candidate.
		resolvedCandidateID := resolveLatestCandidateID(deployments, activeID, preserveCandidateID != 0)
		toDelete := selectDeploymentsToPrune(deployments, activeID, resolvedCandidateID, keepCount)
		for index := range toDelete {
			deployment := toDelete[index]
			if project.OFPDDeploymentID != nil && *project.OFPDDeploymentID == deployment.ID {
				continue
			}
			if err := tx.Where("deployment_id = ?", deployment.ID).Delete(&model.PagesDeploymentFile{}).Error; err != nil {
				return fmt.Errorf("delete deployment files id=%d: %w", deployment.ID, err)
			}
			result := tx.Where("id = ? AND project_id = ?", deployment.ID, projectID).
				Delete(&model.PagesDeployment{})
			if result.Error != nil {
				return fmt.Errorf("delete deployment id=%d: %w", deployment.ID, result.Error)
			}
			if result.RowsAffected == 1 {
				deletedDeployments = append(deletedDeployments, deployment)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}

	for index := range deletedDeployments {
		deployment := deletedDeployments[index]
		removeDeploymentArtifact(ctx, projectID, &deployment)
	}

	logger.InfoF(ctx,
		"[Pages] pruned deployment history: project_id=%d keep=%d deleted=%d",
		projectID, keepCount, len(deletedDeployments),
	)
	return len(deletedDeployments), nil
}

func resolveLatestCandidateID(deployments []model.PagesDeployment, activeID uint, preserve bool) uint {
	if !preserve {
		return 0
	}
	for _, deployment := range deployments {
		if deployment.ID != activeID {
			return deployment.ID
		}
	}
	return 0
}

// selectDeploymentsToPrune returns deployments that should be removed under the
// "at most keepCount, always keep active, fill with newest" policy.
// deployments must be ordered newest-first (id desc).
func selectDeploymentsToPrune(
	deployments []model.PagesDeployment,
	activeID uint,
	preserveCandidateID uint,
	keepCount int,
) []model.PagesDeployment {
	if keepCount <= 0 || len(deployments) <= keepCount {
		return nil
	}

	keepIDs := make(map[uint]struct{}, keepCount)
	// 1) Active is always retained and occupies one slot when present.
	if activeID != 0 {
		// Only count active if it still exists in the list.
		for _, deployment := range deployments {
			if deployment.ID == activeID {
				keepIDs[activeID] = struct{}{}
				break
			}
		}
	}
	// A freshly uploaded manual candidate is temporarily protected in addition
	// to the active deployment. This intentionally permits two rows when the
	// configured history limit is one.
	if preserveCandidateID != 0 {
		for _, deployment := range deployments {
			if deployment.ID == preserveCandidateID {
				keepIDs[preserveCandidateID] = struct{}{}
				break
			}
		}
	}
	now := time.Now()
	for _, deployment := range deployments {
		if deployment.OFPDUploadID != 0 && deployment.OFPDRetainUntil != nil && deployment.OFPDRetainUntil.After(now) {
			keepIDs[deployment.ID] = struct{}{}
		}
	}
	// 2) Fill remaining slots from newest to oldest.
	for _, deployment := range deployments {
		if len(keepIDs) >= keepCount {
			break
		}
		keepIDs[deployment.ID] = struct{}{}
	}

	toDelete := make([]model.PagesDeployment, 0, len(deployments)-len(keepIDs))
	for _, deployment := range deployments {
		if _, keep := keepIDs[deployment.ID]; keep {
			continue
		}
		// Safety: never mark active for deletion.
		if activeID != 0 && deployment.ID == activeID {
			continue
		}
		toDelete = append(toDelete, deployment)
	}
	return toDelete
}

// DeleteDeployment 删除 Pages 部署。
func DeleteDeployment(ctx context.Context, projectID uint, deploymentID uint) error {
	var removed model.PagesDeployment
	err := repository.WithPagesTx(ctx, func(tx *gorm.DB) error {
		var project model.PagesProject
		if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&project, projectID).Error; err != nil {
			return err
		}
		if err := tx.First(&removed, deploymentID).Error; err != nil {
			return err
		}
		if removed.ProjectID != project.ID {
			return newValidationError(errPagesDeploymentMismatch)
		}
		if (project.ActiveDeploymentID != nil && *project.ActiveDeploymentID == removed.ID) ||
			(project.OFPDDeploymentID != nil && *project.OFPDDeploymentID == removed.ID) {
			return newConflictError(errPagesDeleteActiveDeploy)
		}
		if ofpdReadable(&project, &removed) {
			return newConflictError(errPagesDeleteRetainedDeploy)
		}
		if err := tx.Where("deployment_id = ?", removed.ID).Delete(&model.PagesDeploymentFile{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&removed).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	removeDeploymentArtifact(ctx, projectID, &removed)
	return nil
}

func buildDeploymentView(deployment *model.PagesDeployment) DeploymentView {
	if deployment == nil {
		return DeploymentView{}
	}
	return DeploymentView{
		ID:               deployment.ID,
		ProjectID:        deployment.ProjectID,
		DeploymentNumber: deployment.DeploymentNumber,
		Checksum:         deployment.Checksum,
		Status:           deployment.Status,
		UploadID:         deployment.UploadID,
		FileCount:        deployment.FileCount,
		TotalSize:        deployment.TotalSize,
		CreatedBy:        deployment.CreatedBy,
		SourceType:       deployment.SourceType,
		SourceLabel:      deployment.SourceLabel,
		TriggerType:      deployment.TriggerType,
		CreatedAt:        deployment.CreatedAt,
		ActivatedAt:      deployment.ActivatedAt,
	}
}
