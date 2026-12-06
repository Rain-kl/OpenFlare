// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/pagesarchive"
	"gorm.io/gorm"
)

const defaultPagesSnapshotEntryFile = "index.html"
const defaultPagesSnapshotFallbackPath = "/index.html"

// DescribeRouteDeployment resolves the active deployment referenced by a published Pages route.
func DescribeRouteDeployment(ctx context.Context, projectID uint) (*edgeconfig.PagesDeployment, error) {
	if !store.HasPagesProjectsTable(ctx) {
		return nil, errors.New("pages module is unavailable")
	}
	if projectID == 0 {
		return nil, errors.New("no Pages project is bound")
	}
	project, err := store.GetPagesProjectByID(ctx, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errors.New("pages project was not found")
	}
	if err != nil {
		return nil, err
	}
	if err := validateRouteProject(project); err != nil {
		return nil, err
	}
	deployment, err := store.GetPagesDeploymentByID(ctx, *project.ActiveDeploymentID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errors.New("active Pages deployment was not found")
	}
	if err != nil {
		return nil, err
	}
	if deployment.ProjectID != project.ID {
		return nil, errors.New("active Pages deployment does not match")
	}
	if strings.TrimSpace(deployment.Checksum) == "" {
		return nil, errors.New("pages deployment checksum is missing")
	}
	return buildSnapshotPagesDeployment(project, deployment)
}

func buildSnapshotPagesDeployment(
	project *store.PagesProject,
	activeDeployment *store.PagesDeployment,
) (*edgeconfig.PagesDeployment, error) {
	if project == nil || activeDeployment == nil {
		return nil, errors.New("pages project or deployment is empty")
	}
	rootDir, err := pagesarchive.NormalizeLogicalPath(strings.TrimSpace(project.RootDir), true)
	if err != nil {
		return nil, fmt.Errorf("invalid Pages root directory: %w", err)
	}
	entryFile := strings.TrimSpace(project.EntryFile)
	if entryFile == "" {
		entryFile = defaultPagesSnapshotEntryFile
	}
	entryFile, err = pagesarchive.NormalizeLogicalPath(entryFile, false)
	if err != nil {
		return nil, fmt.Errorf("invalid Pages entry file: %w", err)
	}
	fallbackPath := strings.TrimSpace(project.SPAFallbackPath)
	if fallbackPath == "" {
		fallbackPath = defaultPagesSnapshotFallbackPath
	}
	localRoot := edgeconfig.PagesProjectLocalRoot(project.ID)
	if rootDir != "" {
		localRoot = path.Join(localRoot, rootDir)
	}
	return &edgeconfig.PagesDeployment{
		ProjectID:          project.ID,
		ProjectSlug:        strings.TrimSpace(project.Slug),
		DeploymentID:       activeDeployment.ID,
		DeploymentNumber:   activeDeployment.DeploymentNumber,
		Checksum:           strings.TrimSpace(activeDeployment.Checksum),
		EntryFile:          entryFile,
		SPAFallbackEnabled: project.SPAFallbackEnabled,
		SPAFallbackPath:    fallbackPath,
		APIProxyEnabled:    project.APIProxyEnabled,
		APIProxyPath:       strings.TrimSpace(project.APIProxyPath),
		APIProxyPass:       strings.TrimSpace(project.APIProxyPass),
		APIProxyRewrite:    strings.TrimSpace(project.APIProxyRewrite),
		// Root is project-scoped so Agents can swap active packages without
		// re-publishing main config (nginx root stays stable).
		LocalRoot: localRoot,
	}, nil
}
