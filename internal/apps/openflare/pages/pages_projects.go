// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pages

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ListProjects 列出全部 Pages 项目。
func ListProjects(ctx context.Context) ([]View, error) {
	projects, err := repository.ListPagesProjects(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]View, 0, len(projects))
	for _, project := range projects {
		view, err := buildProjectView(ctx, &project)
		if err != nil {
			return nil, err
		}
		views = append(views, *view)
	}
	return views, nil
}

// GetProject 获取 Pages 项目详情。
func GetProject(ctx context.Context, id uint) (*View, error) {
	project, err := repository.GetPagesProjectByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return buildProjectView(ctx, project)
}

// CreateProject 创建 Pages 项目。
func CreateProject(ctx context.Context, input Input) (*View, error) {
	project, err := buildProject(nil, input)
	if err != nil {
		return nil, err
	}
	if err = repository.CreatePagesProjectRecord(ctx, project); err != nil {
		if isUniqueConstraintError(err) {
			return nil, newConflictError(errPagesSlugExists)
		}
		return nil, err
	}
	return buildProjectView(ctx, project)
}

// UpdateProject 更新 Pages 项目。
func UpdateProject(ctx context.Context, id uint, input Input) (*View, error) {
	var project *model.PagesProject
	err := repository.WithPagesTx(ctx, func(tx *gorm.DB) error {
		var existing model.PagesProject
		if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&existing, id).Error; err != nil {
			return err
		}
		updated := existing
		var err error
		project, err = buildProject(&updated, input)
		if err != nil {
			return err
		}
		contentConfigChanged := existing.RootDir != project.RootDir || existing.EntryFile != project.EntryFile
		if contentConfigChanged &&
			existing.ActiveDeploymentID != nil && *existing.ActiveDeploymentID != 0 {
			if err := ensureDeploymentEntry(tx, *existing.ActiveDeploymentID, project.RootDir, project.EntryFile); err != nil {
				return err
			}
		}
		updates := map[string]any{
			"name":                 project.Name,
			"slug":                 project.Slug,
			"description":          project.Description,
			"enabled":              project.Enabled,
			"spa_fallback_enabled": project.SPAFallbackEnabled,
			"spa_fallback_path":    project.SPAFallbackPath,
			"api_proxy_enabled":    project.APIProxyEnabled,
			"api_proxy_path":       project.APIProxyPath,
			"api_proxy_pass":       project.APIProxyPass,
			"api_proxy_rewrite":    project.APIProxyRewrite,
			"root_dir":             project.RootDir,
			"entry_file":           project.EntryFile,
		}
		if contentConfigChanged {
			updates["content_config_version"] = existing.ContentConfigVersion + 1
			source, sourceErr := repository.LockPagesProjectSourceByProjectIDTx(tx, existing.ID)
			if sourceErr != nil && !errors.Is(sourceErr, gorm.ErrRecordNotFound) {
				return sourceErr
			}
			if sourceErr == nil {
				if err := fenceAndNormalizeRuntime(tx, source.ID); err != nil {
					return err
				}
			}
		}
		return tx.Model(&existing).Updates(updates).Error
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return nil, newConflictError(errPagesSlugExists)
		}
		return nil, err
	}
	return buildProjectView(ctx, project)
}

// DeleteProject 删除 Pages 项目。
func DeleteProject(ctx context.Context, id uint) error {
	project, err := repository.GetPagesProjectByID(ctx, id)
	if err != nil {
		return err
	}
	var deployments []model.PagesDeployment
	err = repository.WithPagesTx(ctx, func(tx *gorm.DB) error {
		var lockedProject model.PagesProject
		if err := tx.Clauses(clause.Locking{Strength: pagesRowLockStrength}).First(&lockedProject, project.ID).Error; err != nil {
			return err
		}
		if tx.Migrator().HasTable(&model.ProxyRoute{}) {
			var routeCount int64
			if err := tx.Model(&model.ProxyRoute{}).
				Where("pages_project_id = ?", project.ID).
				Count(&routeCount).Error; err != nil {
				return err
			}
			if routeCount > 0 {
				return newConflictError(errPagesDeleteReferenced)
			}
		}
		source, sourceErr := repository.LockPagesProjectSourceByProjectIDTx(tx, project.ID)
		if sourceErr != nil && !errors.Is(sourceErr, gorm.ErrRecordNotFound) {
			return sourceErr
		}
		if sourceErr == nil {
			if _, runtimeErr := repository.LockPagesProjectSourceRuntimeBySourceIDTx(tx, source.ID); runtimeErr != nil &&
				!errors.Is(runtimeErr, gorm.ErrRecordNotFound) {
				return runtimeErr
			}
			if err := repository.DeletePagesProjectSourceRuntimeBySourceIDTx(tx, source.ID); err != nil {
				return err
			}
			if err := repository.DeletePagesProjectSourceTx(tx, source); err != nil {
				return err
			}
		}
		if err := tx.Where("project_id = ?", project.ID).Find(&deployments).Error; err != nil {
			return err
		}
		if err := tx.Where(
			"deployment_id IN (?)",
			tx.Model(&model.PagesDeployment{}).Select("id").Where("project_id = ?", project.ID),
		).Delete(&model.PagesDeploymentFile{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", project.ID).Delete(&model.PagesDeployment{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&lockedProject).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	for index := range deployments {
		removeDeploymentArtifact(ctx, project.ID, &deployments[index])
	}
	return nil
}

func buildProject(existing *model.PagesProject, input Input) (*model.PagesProject, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, newValidationError(errPagesNameRequired)
	}
	slug := normalizePagesSlug(input.Slug)
	if slug == "" {
		slug = normalizePagesSlug(name)
	}
	if !pagesSlugPattern.MatchString(slug) {
		return nil, newValidationError(errPagesSlugInvalid)
	}
	if existing == nil {
		existing = &model.PagesProject{OwnerUserID: input.OwnerUserID}
	}
	existing.Name = name
	existing.Slug = slug
	existing.Description = strings.TrimSpace(input.Description)
	existing.Enabled = input.Enabled
	existing.SPAFallbackEnabled = input.SPAFallbackEnabled
	fallbackPath, err := normalizePagesFallbackPath(input.SPAFallbackPath)
	if err != nil {
		return nil, err
	}
	existing.SPAFallbackPath = fallbackPath

	existing.APIProxyEnabled = input.APIProxyEnabled
	apiProxyPath := strings.TrimSpace(input.APIProxyPath)
	apiProxyPass := strings.TrimSpace(input.APIProxyPass)
	apiProxyRewrite := strings.TrimSpace(input.APIProxyRewrite)

	if existing.APIProxyEnabled {
		if apiProxyPath == "" {
			return nil, newValidationError(errPagesAPIProxyPathRequired)
		}
		if !strings.HasPrefix(apiProxyPath, "/") {
			return nil, newValidationError(errPagesAPIProxyPathPrefix)
		}
		if apiProxyPass == "" {
			return nil, newValidationError(errPagesAPIProxyPassRequired)
		}
		parsedURL, err := url.Parse(apiProxyPass)
		if err != nil || (parsedURL.Scheme != remoteSourceSchemeHTTP && parsedURL.Scheme != remoteSourceSchemeHTTPS) || parsedURL.Host == "" {
			return nil, newValidationError(errPagesAPIProxyPassInvalid)
		}
	}
	existing.APIProxyPath = apiProxyPath
	existing.APIProxyPass = apiProxyPass
	existing.APIProxyRewrite = apiProxyRewrite

	rootDir, err := validateAndNormalizePagesRootDir(input.RootDir)
	if err != nil {
		return nil, err
	}
	existing.RootDir = rootDir
	entryFile, err := validateAndNormalizePagesEntryFile(input.EntryFile)
	if err != nil {
		return nil, err
	}
	existing.EntryFile = entryFile

	return existing, nil
}

func buildProjectView(ctx context.Context, project *model.PagesProject) (*View, error) {
	if project == nil {
		return nil, newNotFoundError(errPagesProjectNotFound)
	}
	view := &View{
		ID:                 project.ID,
		Name:               project.Name,
		Slug:               project.Slug,
		Description:        project.Description,
		Enabled:            project.Enabled,
		SPAFallbackEnabled: project.SPAFallbackEnabled,
		SPAFallbackPath:    normalizeStoredPagesFallbackPath(project.SPAFallbackPath),
		APIProxyEnabled:    project.APIProxyEnabled,
		APIProxyPath:       project.APIProxyPath,
		APIProxyPass:       project.APIProxyPass,
		APIProxyRewrite:    project.APIProxyRewrite,
		RootDir:            project.RootDir,
		EntryFile:          project.EntryFile,
		ActiveDeploymentID: project.ActiveDeploymentID,
		OFPDDeploymentID:   project.OFPDDeploymentID,
		CreatedAt:          project.CreatedAt,
		UpdatedAt:          project.UpdatedAt,
	}
	count, err := repository.CountPagesDeploymentsByProjectID(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	view.DeploymentCount = count
	if project.ActiveDeploymentID != nil && *project.ActiveDeploymentID != 0 {
		deployment, err := repository.GetPagesDeploymentByID(ctx, *project.ActiveDeploymentID)
		if err == nil {
			active := buildDeploymentView(deployment)
			view.ActiveDeployment = &active
		}
	}
	return view, nil
}
