// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func pagesDB(ctx context.Context) (*gorm.DB, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	return conn, nil
}

// HasPagesProjectsTable 判断 Pages 项目表是否已迁移。
func HasPagesProjectsTable(ctx context.Context) bool {
	conn := db.DB(ctx)
	if conn == nil {
		return false
	}
	return conn.Migrator().HasTable(&PagesProject{})
}

// ListPagesProjects 列出全部 Pages 项目。
func ListPagesProjects(ctx context.Context) ([]PagesProject, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	var projects []PagesProject
	if err := conn.Order("id desc").Find(&projects).Error; err != nil {
		return nil, err
	}
	return projects, nil
}

// GetPagesProjectByID 按 ID 查询 Pages 项目。
func GetPagesProjectByID(ctx context.Context, id uint) (*PagesProject, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	var project PagesProject
	if err := conn.First(&project, id).Error; err != nil {
		return nil, err
	}
	return &project, nil
}

// CreatePagesProjectRecord 创建 Pages 项目。
func CreatePagesProjectRecord(ctx context.Context, project *PagesProject) error {
	conn, err := pagesDB(ctx)
	if err != nil {
		return err
	}
	return conn.Create(project).Error
}

// ListPagesDeployments 列出项目的全部部署。
func ListPagesDeployments(ctx context.Context, projectID uint) ([]PagesDeployment, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	var deployments []PagesDeployment
	if err := conn.Where("project_id = ?", projectID).Order("id desc").Find(&deployments).Error; err != nil {
		return nil, err
	}
	return deployments, nil
}

// GetPagesDeploymentByID 按 ID 查询 Pages 部署。
func GetPagesDeploymentByID(ctx context.Context, id uint) (*PagesDeployment, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	var deployment PagesDeployment
	if err := conn.First(&deployment, id).Error; err != nil {
		return nil, err
	}
	return &deployment, nil
}

// ListPagesDeploymentFiles 列出部署文件清单。
func ListPagesDeploymentFiles(ctx context.Context, deploymentID uint) ([]PagesDeploymentFile, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	var files []PagesDeploymentFile
	if err := conn.Where("deployment_id = ?", deploymentID).Order("path asc").Find(&files).Error; err != nil {
		return nil, err
	}
	return files, nil
}

// CountPagesDeploymentsByProjectID 统计项目部署数量。
func CountPagesDeploymentsByProjectID(ctx context.Context, projectID uint) (int64, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return 0, err
	}
	var count int64
	if err := conn.Model(&PagesDeployment{}).Where("project_id = ?", projectID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// UpdateProject applies validated Pages settings to a locked project.
func UpdateProject(ctx context.Context, project *PagesProject, updates map[string]any) error {
	return db.DB(ctx).Model(project).Updates(updates).Error
}

// DeleteProject removes all deployments and the locked project.
func DeleteProject(ctx context.Context, project *PagesProject) error {
	conn := db.DB(ctx)
	deployments := conn.Model(&PagesDeployment{}).Where("project_id = ?", project.ID)
	if err := conn.Where("deployment_id IN (?)", deployments.Select("id")).Delete(&PagesDeploymentFile{}).Error; err != nil {
		return err
	}
	if err := conn.Where("project_id = ?", project.ID).Delete(&PagesDeployment{}).Error; err != nil {
		return err
	}
	return conn.Delete(project).Error
}

// LockDeployment locks a deployment for package replacement.
func LockDeployment(ctx context.Context, id uint) (*PagesDeployment, error) {
	var deployment PagesDeployment
	err := db.DB(ctx).Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&deployment, id).Error
	return &deployment, err
}

// NextDeploymentNumber reads the next history sequence under the project lock.
func NextDeploymentNumber(ctx context.Context, projectID uint) (int, error) {
	var maxNumber int
	err := db.DB(ctx).Model(&PagesDeployment{}).Where("project_id = ?", projectID).
		Select("COALESCE(MAX(deployment_number), 0)").Scan(&maxNumber).Error
	return maxNumber + 1, err
}

// CreateDeployment stores a new deployment and reports whether it was inserted.
func CreateDeployment(ctx context.Context, deployment *PagesDeployment, ignoreConflict bool) (bool, error) {
	conn := db.DB(ctx)
	if ignoreConflict {
		conn = conn.Clauses(clause.OnConflict{DoNothing: true})
	}
	result := conn.Create(deployment)
	return result.RowsAffected == 1, result.Error
}

// CreateDeploymentFiles stores the manifest for an inserted deployment.
func CreateDeploymentFiles(ctx context.Context, deploymentID uint, files []PagesDeploymentFile) error {
	if len(files) == 0 {
		return nil
	}
	for index := range files {
		files[index].DeploymentID = deploymentID
	}
	return db.DB(ctx).Create(&files).Error
}

// HasDeploymentFile checks whether a resolved entry exists in the manifest.
func HasDeploymentFile(ctx context.Context, deploymentID uint, path string) (bool, error) {
	var count int64
	err := db.DB(ctx).Model(&PagesDeploymentFile{}).
		Where("deployment_id = ? AND path = ?", deploymentID, path).Count(&count).Error
	return count != 0, err
}

// DeleteDeployment removes a deployment and its manifest.
func DeleteDeployment(ctx context.Context, projectID, deploymentID uint) (bool, error) {
	conn := db.DB(ctx)
	if err := conn.Where("deployment_id = ?", deploymentID).Delete(&PagesDeploymentFile{}).Error; err != nil {
		return false, err
	}
	result := conn.Where("id = ? AND project_id = ?", deploymentID, projectID).Delete(&PagesDeployment{})
	return result.RowsAffected == 1, result.Error
}

// AttachLegacyUpload stores the migrated upload for a deployment with no assigned upload.
func AttachLegacyUpload(ctx context.Context, projectID, deploymentID uint, uploadID uint64) (bool, error) {
	result := db.DB(ctx).Model(&PagesDeployment{}).
		Where("id = ? AND project_id = ? AND upload_id = 0", deploymentID, projectID).
		Updates(map[string]any{"upload_id": uploadID, "artifact_path": ""})
	return result.RowsAffected == 1, result.Error
}

// HasUploadReference checks both archive formats for live references.
func HasUploadReference(ctx context.Context, uploadID uint64) (bool, error) {
	var count int64
	err := db.DB(ctx).Model(&PagesDeployment{}).
		Where("upload_id = ? OR ofpd_upload_id = ?", uploadID, uploadID).Count(&count).Error
	return count != 0, err
}
