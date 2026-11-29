// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/websocket"
	"github.com/Rain-kl/Wavelet/internal/apps/upload"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func ensureDeploymentEntry(conn *gorm.DB, deploymentID uint, rootDir, entryFile string) error {
	targetPath := entryFile
	if rootDir != "" {
		targetPath = path.Join(rootDir, entryFile)
	}
	var count int64
	if err := conn.Model(&model.PagesDeploymentFile{}).
		Where("deployment_id = ? AND path = ?", deploymentID, targetPath).
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%s: %s", errPagesEntryFileMissing, targetPath)
	}
	return nil
}

// ActivateDeployment 激活 Pages 部署。
func ActivateDeployment(ctx context.Context, projectID uint, deploymentID uint) (*View, error) {
	return ActivateDeploymentAs(ctx, projectID, deploymentID, "system:pages-manual-activation")
}

// ActivateDeploymentAs activates a historical deployment and fences any
// configured source when the active deployment actually changes.
func ActivateDeploymentAs(ctx context.Context, projectID uint, deploymentID uint, actor string) (*View, error) {
	if err := ensureActivationDeploymentUpload(ctx, projectID, deploymentID); err != nil {
		return nil, err
	}
	audit, err := activateDeploymentTransaction(ctx, projectID, deploymentID, time.Now())
	if err != nil {
		return nil, err
	}
	if audit.Noop {
		return GetProject(ctx, projectID)
	}
	websocket.NotifyAgentConfigChanged(ctx)
	logger.InfoF(ctx,
		"[Pages] manual activation: actor=%s project_id=%d old_deployment_id=%d new_deployment_id=%d source_type=%s source_identity=%s auto_disabled=%t",
		strings.TrimSpace(actor), projectID, audit.OldDeploymentID, deploymentID,
		audit.SourceType, audit.SourceIdentity, audit.AutoDisabled,
	)
	limits := resolvePagesLimits(ctx)
	if pruneErr := pruneProjectDeploymentHistory(ctx, projectID, limits.HistoryCount, 0); pruneErr != nil {
		logger.ErrorF(ctx,
			"[Pages] strict prune after activation failed: project_id=%d keep=%d error=%v",
			projectID, limits.HistoryCount, pruneErr,
		)
	}
	return GetProject(ctx, projectID)
}

func ensureActivationDeploymentUpload(ctx context.Context, projectID uint, deploymentID uint) error {
	deployment, err := repository.GetPagesDeploymentByID(ctx, deploymentID)
	if err != nil {
		return err
	}
	if deployment.ProjectID != projectID {
		return newValidationError(errPagesDeploymentMismatch)
	}
	if deployment.UploadID != 0 {
		return nil
	}
	return ensureDeploymentUploadRecord(ctx, deployment)
}

func activateDeploymentTransaction(
	ctx context.Context,
	projectID uint,
	deploymentID uint,
	now time.Time,
) (deploymentActivationAudit, error) {
	audit := deploymentActivationAudit{}
	err := repository.WithPagesTx(ctx, func(tx *gorm.DB) error {
		var project model.PagesProject
		if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&project, projectID).Error; err != nil {
			return err
		}
		if project.ActiveDeploymentID != nil {
			audit.OldDeploymentID = *project.ActiveDeploymentID
		}
		if audit.OldDeploymentID == deploymentID {
			audit.Noop = true
			return nil
		}

		sourceState, err := lockDeploymentActivationSource(tx, project.ID)
		if err != nil {
			return err
		}
		deployment, err := loadDeploymentActivationTarget(tx, &project, deploymentID)
		if err != nil {
			return err
		}
		if err := fenceDeploymentActivationSource(tx, sourceState, deployment, &audit); err != nil {
			return err
		}
		return switchActiveDeploymentTx(tx, &project, deployment, now)
	})
	return audit, err
}

func lockDeploymentActivationSource(tx *gorm.DB, projectID uint) (*deploymentActivationSource, error) {
	source, err := repository.LockPagesProjectSourceByProjectIDTx(tx, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	runtime, err := repository.LockPagesProjectSourceRuntimeBySourceIDTx(tx, source.ID)
	if err != nil {
		return nil, err
	}
	return &deploymentActivationSource{Source: source, Runtime: runtime}, nil
}

func loadDeploymentActivationTarget(
	tx *gorm.DB,
	project *model.PagesProject,
	deploymentID uint,
) (*model.PagesDeployment, error) {
	var deployment model.PagesDeployment
	if err := tx.First(&deployment, deploymentID).Error; err != nil {
		return nil, err
	}
	if deployment.ProjectID != project.ID {
		return nil, newValidationError(errPagesDeploymentMismatch)
	}
	rootDir, err := validateAndNormalizePagesRootDir(project.RootDir)
	if err != nil {
		return nil, err
	}
	entryFile, err := validateAndNormalizePagesEntryFile(project.EntryFile)
	if err != nil {
		return nil, err
	}
	if err := ensureDeploymentEntry(tx, deployment.ID, rootDir, entryFile); err != nil {
		return nil, err
	}
	var uploadRecord model.Upload
	if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).
		Where("id = ?", deployment.UploadID).
		First(&uploadRecord).Error; err != nil {
		return nil, newNotFoundError(errPagesPackageUploadMissing)
	}
	if uploadRecord.Status != model.UploadStatusUsed || uploadRecord.Type != upload.ReservedPagesDeploymentType {
		return nil, newNotFoundError(errPagesPackageUploadMissing)
	}
	return &deployment, nil
}

func fenceDeploymentActivationSource(
	tx *gorm.DB,
	state *deploymentActivationSource,
	deployment *model.PagesDeployment,
	audit *deploymentActivationAudit,
) error {
	if state == nil {
		return nil
	}
	audit.SourceType = state.Source.SourceType
	audit.SourceIdentity = state.Source.SourceIdentity
	audit.AutoDisabled = state.Source.AutoUpdateEnabled
	if err := repository.UpdatePagesProjectSourceTx(tx, state.Source, map[string]any{
		sourceColumnConfigVersion:     state.Source.ConfigVersion + 1,
		sourceColumnAutoUpdateEnabled: false,
	}); err != nil {
		return err
	}
	if deployment.SourceIdentity != nil && *deployment.SourceIdentity == state.Source.SourceIdentity &&
		deployment.SourceRevision != nil {
		state.Runtime.LastAppliedRevision = *deployment.SourceRevision
		state.Runtime.LastAppliedDetail = deployment.SourceMeta
	} else {
		state.Runtime.LastAppliedRevision = ""
		state.Runtime.LastAppliedDetail = ""
	}
	return repository.UpdatePagesProjectSourceRuntimeTx(tx, state.Runtime, map[string]any{
		"last_applied_revision":           state.Runtime.LastAppliedRevision,
		"last_applied_detail":             state.Runtime.LastAppliedDetail,
		sourceRuntimeColumnSyncStatus:     normalizedSourceRuntimeStatus(state.Runtime),
		sourceRuntimeColumnLeaseToken:     "",
		sourceRuntimeColumnLeaseExpiresAt: nil,
	})
}

func switchActiveDeploymentTx(
	tx *gorm.DB,
	project *model.PagesProject,
	deployment *model.PagesDeployment,
	now time.Time,
) error {
	if err := tx.Model(&model.PagesDeployment{}).
		Where("project_id = ?", project.ID).
		Update("status", model.PagesDeploymentStatusUploaded).Error; err != nil {
		return err
	}
	if err := tx.Model(deployment).Updates(map[string]any{
		pagesDeploymentColumnStatus: model.PagesDeploymentStatusActive,
		"activated_at":              &now,
	}).Error; err != nil {
		return err
	}
	return tx.Model(project).Update("active_deployment_id", deployment.ID).Error
}

// ensureDeploymentInActiveSnapshot allows download of a specific deployment when
// it is the project's current active deployment and the project is used by the
// active main config.
func ensureDeploymentInActiveSnapshot(ctx context.Context, deploymentID uint) error {
	deployment, err := repository.GetPagesDeploymentByID(ctx, deploymentID)
	if err != nil {
		return err
	}
	project, err := repository.GetPagesProjectByID(ctx, deployment.ProjectID)
	if err != nil {
		return err
	}
	if project.ActiveDeploymentID == nil || *project.ActiveDeploymentID != deployment.ID {
		return newValidationError(errPagesPackageNotInActiveConfig)
	}
	return ensureProjectInActiveConfig(ctx, project.ID)
}

// ensureProjectInActiveConfig checks that the Pages project is referenced by at
// least one pages route in the active main config snapshot.
func ensureProjectInActiveConfig(ctx context.Context, projectID uint) error {
	version, err := repository.GetActiveConfigVersion(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return newValidationError(errPagesPackageNotInActiveConfig)
		}
		return err
	}
	routes, err := parseSnapshotRoutes(version.SnapshotJSON)
	if err != nil {
		return err
	}
	for _, route := range routes {
		if !strings.EqualFold(strings.TrimSpace(route.UpstreamType), "pages") {
			continue
		}
		if route.PagesProjectID != nil && *route.PagesProjectID == projectID {
			return nil
		}
		if route.PagesDeployment == nil {
			continue
		}
		if route.PagesDeployment.ProjectID == projectID {
			return nil
		}
		if route.PagesDeployment.DeploymentID == 0 {
			continue
		}
		if route.PagesDeployment.DeploymentID != 0 {
			// Historical snapshot may only pin deployment_id.
			snapDeployment, snapErr := repository.GetPagesDeploymentByID(ctx, route.PagesDeployment.DeploymentID)
			if snapErr != nil {
				continue
			}
			if snapDeployment.ProjectID == projectID {
				return nil
			}
		}
	}
	return newValidationError(errPagesPackageNotInActiveConfig)
}

func parseSnapshotRoutes(snapshotJSON string) ([]snapshotRouteRef, error) {
	text := strings.TrimSpace(snapshotJSON)
	if text == "" {
		return []snapshotRouteRef{}, nil
	}
	if strings.HasPrefix(text, "[") {
		var routes []snapshotRouteRef
		if err := json.Unmarshal([]byte(text), &routes); err != nil {
			return nil, newValidationError(errPagesInvalidSnapshotFormat)
		}
		return routes, nil
	}
	var snapshot struct {
		Routes []snapshotRouteRef `json:"routes"`
	}
	if err := json.Unmarshal([]byte(text), &snapshot); err != nil {
		return nil, newValidationError(errPagesInvalidSnapshotFormat)
	}
	return snapshot.Routes, nil
}
