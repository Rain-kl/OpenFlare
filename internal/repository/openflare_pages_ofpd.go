// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	pagesSQLPostgres      = "postgres"
	pagesOFPDBuildAfter   = "ofpd_build_after"
	pagesOFPDBuildToken   = "ofpd_build_token"
	pagesDeploymentStatus = "status"
)

// ClaimPagesOFPD fences each deployment independently. A nonzero ID targets
// the newly activated deployment, while a scheduled sweep can take any due work.
func ClaimPagesOFPD(ctx context.Context, deploymentID uint, now, expires time.Time, token string) (*model.PagesDeployment, error) {
	var result *model.PagesDeployment
	err := WithPagesTx(ctx, func(tx *gorm.DB) error {
		eligible := tx.Model(&model.PagesDeployment{}).
			Where("ofpd_upload_id = 0 AND (upload_id <> 0 OR artifact_path <> '')").
			Where("ofpd_build_after IS NULL OR ofpd_build_after <= ?", now)
		if deploymentID != 0 {
			eligible = eligible.Where("id = ? AND status = ?", deploymentID, model.PagesDeploymentStatusActive)
		}
		lock := clause.Locking{Strength: pagesRowLockStrength}
		if tx.Name() == pagesSQLPostgres {
			lock.Options = "SKIP LOCKED"
		}
		var deployment model.PagesDeployment
		err := eligible.Session(&gorm.Session{}).Clauses(lock).
			Order("CASE WHEN status = 'active' THEN 0 ELSE 1 END").
			Order("id ASC").Take(&deployment).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		update := eligible.Where("id = ?", deployment.ID).
			Updates(map[string]any{pagesOFPDBuildToken: token, pagesOFPDBuildAfter: expires})
		if update.Error == nil && update.RowsAffected == 1 {
			result = &deployment
		}
		return update.Error
	})
	return result, err
}

// RenewPagesOFPDClaim extends only the current, unexpired build claim.
func RenewPagesOFPDClaim(ctx context.Context, deploymentID uint, token string, now, expires time.Time) (bool, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return false, err
	}
	result := conn.Model(&model.PagesDeployment{}).
		Where("id = ? AND ofpd_build_token = ? AND ofpd_build_after > ?", deploymentID, token, now).
		Update(pagesOFPDBuildAfter, expires)
	return result.RowsAffected == 1, result.Error
}

// SwitchPagesDeploymentTx advances the release pointer in its activation transaction.
func SwitchPagesDeploymentTx(tx *gorm.DB, project *model.PagesProject, deployment *model.PagesDeployment, now, retainUntil time.Time) error {
	if err := tx.Model(&model.PagesDeployment{}).
		Where("project_id = ?", project.ID).
		Update(pagesDeploymentStatus, model.PagesDeploymentStatusUploaded).Error; err != nil {
		return err
	}
	if err := tx.Model(deployment).Updates(map[string]any{
		pagesDeploymentStatus: model.PagesDeploymentStatusActive, "activated_at": &now,
	}).Error; err != nil {
		return err
	}
	sequence := project.ReleaseSequence + 1
	if err := tx.Model(project).Updates(map[string]any{
		"active_deployment_id": deployment.ID,
		"release_sequence":     sequence,
	}).Error; err != nil {
		return err
	}
	if deployment.OFPDUploadID == 0 {
		return nil
	}
	return publishPagesOFPDTx(tx, project, deployment.ID, sequence, retainUntil)
}

// AttachPagesOFPD publishes a prepared artifact only for the current build claim.
func AttachPagesOFPD(ctx context.Context, deployment *model.PagesDeployment, artifactID uint64, token string, now, retainUntil time.Time) (bool, error) {
	var attached bool
	err := WithPagesTx(ctx, func(tx *gorm.DB) error {
		project, err := LockPagesProjectByIDTx(tx, deployment.ProjectID)
		if err != nil {
			return err
		}
		update := tx.Model(&model.PagesDeployment{}).
			Where("id = ? AND project_id = ? AND upload_id = ? AND ofpd_upload_id = 0", deployment.ID, project.ID, deployment.UploadID).
			Where("ofpd_build_token = ? AND ofpd_build_after > ?", token, now).
			Updates(map[string]any{"ofpd_upload_id": artifactID, pagesOFPDBuildToken: "", pagesOFPDBuildAfter: nil})
		if update.Error != nil || update.RowsAffected != 1 {
			return update.Error
		}
		attached = true
		if project.ActiveDeploymentID != nil && *project.ActiveDeploymentID == deployment.ID {
			return publishPagesOFPDTx(tx, project, deployment.ID, project.ReleaseSequence, retainUntil)
		}
		return nil
	})
	return attached && err == nil, err
}

func publishPagesOFPDTx(tx *gorm.DB, project *model.PagesProject, deploymentID uint, sequence int64, retainUntil time.Time) error {
	if previous := project.OFPDDeploymentID; previous != nil && *previous != deploymentID {
		if err := tx.Model(&model.PagesDeployment{}).
			Where("id = ? AND project_id = ?", *previous, project.ID).
			Update("ofpd_retain_until", retainUntil).Error; err != nil {
			return err
		}
	}
	if err := tx.Model(&model.PagesDeployment{}).
		Where("id = ? AND project_id = ?", deploymentID, project.ID).
		Update("ofpd_retain_until", nil).Error; err != nil {
		return err
	}
	return tx.Model(project).Updates(map[string]any{
		"ofpd_deployment_id":    deploymentID,
		"ofpd_release_sequence": sequence,
	}).Error
}

// DeferPagesOFPD releases a claim without affecting a newer retry.
func DeferPagesOFPD(ctx context.Context, deploymentID uint, token string, retryAt time.Time) error {
	conn, err := pagesDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&model.PagesDeployment{}).
		Where("id = ? AND ofpd_build_token = ?", deploymentID, token).
		Updates(map[string]any{pagesOFPDBuildToken: "", pagesOFPDBuildAfter: retryAt}).Error
}
