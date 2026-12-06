// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"slices"
	"strings"

	cppages "github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
)

// PagesView aliases cppages.View for Swagger documentation resolution.
type PagesView = cppages.View

// PagesSourceView aliases cppages.SourceView for Swagger documentation resolution.
type PagesSourceView = cppages.SourceView

// PagesSourceUpdateResult aliases cppages.SourceUpdateResult for Swagger documentation resolution.
type PagesSourceUpdateResult = cppages.SourceUpdateResult

// PagesSourceActionReceipt aliases cppages.SourceActionReceipt for Swagger documentation resolution.
type PagesSourceActionReceipt = cppages.SourceActionReceipt

// PagesDeploymentView aliases cppages.DeploymentView for Swagger documentation resolution.
type PagesDeploymentView = cppages.DeploymentView

// PagesDeploymentFileView aliases cppages.DeploymentFileView for Swagger documentation resolution.
type PagesDeploymentFileView = cppages.DeploymentFileView

// PagesProjectList wraps all static Pages projects.
type PagesProjectList struct {
	Results []PagesView `json:"results"`
}

// PagesProjectDeleted confirms deletion of a static Pages project.
type PagesProjectDeleted struct {
	ProjectID string `json:"project_id"`
	State     string `json:"state"`
}

// PagesDeploymentList wraps deployments belonging to a static Pages project.
type PagesDeploymentList struct {
	Results []PagesDeploymentView `json:"results"`
}

// PagesDeploymentDeleted confirms deletion of a non-active static Pages deployment.
type PagesDeploymentDeleted struct {
	ProjectID    string `json:"project_id"`
	DeploymentID string `json:"deployment_id"`
	State        string `json:"state"`
}

// PagesDeploymentFileList wraps file entries inside a static Pages deployment.
type PagesDeploymentFileList struct {
	Results []PagesDeploymentFileView `json:"results"`
}

// PagesCreateBody creates a static Pages project.
type PagesCreateBody struct {
	// Project display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Unique lowercase URL slug.
	Slug string `json:"slug" binding:"required" minLength:"1" maxLength:"128"`
	// Optional description.
	Description string `json:"description,omitempty" maxLength:"500"`
	// Whether the Pages project is enabled (defaults to true).
	Enabled *bool `json:"enabled,omitempty"`
	// Enable SPA history fallback to spa_fallback_path on 404.
	SpaFallbackEnabled bool `json:"spa_fallback_enabled,omitempty"`
	// SPA fallback document path relative to root_dir (for example /index.html).
	SpaFallbackPath string `json:"spa_fallback_path,omitempty" maxLength:"255"`
	// Enable built-in API reverse proxy rewrite rule.
	APIProxyEnabled bool `json:"api_proxy_enabled,omitempty"`
	// URL prefix path matched by the API proxy (must start with /).
	APIProxyPath string `json:"api_proxy_path,omitempty" maxLength:"255"`
	// Target origin URL when api_proxy_enabled is true.
	APIProxyPass string `json:"api_proxy_pass,omitempty" maxLength:"500"`
	// Optional path rewrite rule for proxied API requests.
	APIProxyRewrite string `json:"api_proxy_rewrite,omitempty" maxLength:"255"`
	// Artifact subdirectory served as site root.
	RootDir string `json:"root_dir,omitempty" maxLength:"255"`
	// Default directory index file name (defaults to index.html).
	EntryFile string `json:"entry_file,omitempty" maxLength:"255"`
}

// PagesUpdateBody partially updates a static Pages project, preserving omitted fields.
type PagesUpdateBody struct {
	// Updated display name.
	Name *string `json:"name,omitempty" minLength:"1" maxLength:"128"`
	// Updated lowercase URL slug.
	Slug *string `json:"slug,omitempty" minLength:"1" maxLength:"128"`
	// Updated description.
	Description *string `json:"description,omitempty" maxLength:"500"`
	// Enable or disable serving for this project.
	Enabled *bool `json:"enabled,omitempty"`
	// Toggle SPA history fallback.
	SpaFallbackEnabled *bool `json:"spa_fallback_enabled,omitempty"`
	// Updated SPA fallback document path.
	SpaFallbackPath *string `json:"spa_fallback_path,omitempty" maxLength:"255"`
	// Toggle API proxy rule.
	APIProxyEnabled *bool `json:"api_proxy_enabled,omitempty"`
	// Updated API proxy path prefix.
	APIProxyPath *string `json:"api_proxy_path,omitempty" maxLength:"255"`
	// Updated API proxy upstream URL.
	APIProxyPass *string `json:"api_proxy_pass,omitempty" maxLength:"500"`
	// Updated API proxy path rewrite rule.
	APIProxyRewrite *string `json:"api_proxy_rewrite,omitempty" maxLength:"255"`
	// Updated root directory inside uploaded artifacts.
	RootDir *string `json:"root_dir,omitempty" maxLength:"255"`
	// Updated entry file name.
	EntryFile *string `json:"entry_file,omitempty" maxLength:"255"`
}

// PagesSourceBody configures remote URL or GitHub Release synchronization for a Pages project.
type PagesSourceBody struct {
	// Source mode: github_release or remote_url.
	SourceType string `json:"source_type" binding:"required" enums:"github_release,remote_url"`
	// Archive download URL when source_type is remote_url.
	RemoteURL string `json:"remote_url,omitempty" maxLength:"2048"`
	// Allow TLS verification bypass when downloading remote_url.
	AllowInsecure bool `json:"allow_insecure,omitempty"`
	// GitHub repository URL or owner/repo when source_type is github_release.
	RepositoryURL string `json:"repository_url,omitempty" maxLength:"255"`
	// Release selector: latest or tag.
	ReleaseSelector string `json:"release_selector,omitempty" enums:"latest,tag"`
	// Exact tag when release_selector is tag.
	ReleaseTag string `json:"release_tag,omitempty" maxLength:"128"`
	// Release asset filename filter.
	AssetName string `json:"asset_name,omitempty" maxLength:"255"`
	// Enable scheduled automatic checks and synchronization.
	AutoUpdateEnabled bool `json:"auto_update_enabled,omitempty"`
	// Automatic check interval in minutes.
	CheckIntervalMinutes int `json:"check_interval_minutes,omitempty" minimum:"0" maximum:"10080"`
}

// PagesSourceActionBody dispatches a source check or sync task.
type PagesSourceActionBody struct {
	// Source task action: check or sync.
	Action string `json:"action" binding:"required" enums:"check,sync"`
	// Optional previously observed revision identifier to confirm synchronization.
	ConfirmedRevision string `json:"confirmed_revision,omitempty" maxLength:"255"`
}

// PagesDeploymentURLBody pulls a static Pages package from a remote URL.
type PagesDeploymentURLBody struct {
	// Remote ZIP/tar.gz package URL to ingest as a new Pages deployment.
	URL string `json:"url" binding:"required" minLength:"1" maxLength:"2048"`
}

func registerPagesBindings(handlers map[string]operationFunc) {
	handlers["openflare_pages_list"] = listPagesProjects
	handlers["openflare_pages_get"] = getPagesProject
	handlers["openflare_pages_create"] = createPagesProject
	handlers["openflare_pages_update"] = updatePagesProject
	handlers["openflare_pages_delete"] = deletePagesProject
	handlers["openflare_pages_source_get"] = getPagesSource
	handlers["openflare_pages_source_update"] = updatePagesSource
	handlers["openflare_pages_source_delete"] = deletePagesSource
	handlers["openflare_pages_source_action"] = dispatchPagesSourceAction
	handlers["openflare_pages_deployments_list"] = listPagesDeployments
	handlers["openflare_pages_deployment_from_url"] = uploadPagesDeploymentFromURL
	handlers["openflare_pages_deployment_activate"] = activatePagesDeployment
	handlers["openflare_pages_deployment_delete"] = deletePagesDeployment
	handlers["openflare_pages_deployment_files"] = listPagesDeploymentFiles
}

// @ID openflare_pages_list
// @Summary List static Pages projects
// @Description Return all static Pages projects and their active deployment summaries.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=PagesProjectList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"pages list","scope":"pages:read","effect":"read"}
// @Router /api/v1/automation/pages [get]
func listPagesProjects(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := cppages.ListProjects(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list pages projects", err)
	}
	return PagesProjectList{Results: items}, nil
}

// @ID openflare_pages_get
// @Summary Get a static Pages project
// @Description Return settings, active deployment status, and counters for one static Pages project.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Success 200 {object} OperationResponse{data=PagesView}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"pages get","scope":"pages:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id} [get]
func getPagesProject(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cppages.GetProject(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get pages project", err)
	}
	return item, nil
}

// @ID openflare_pages_create
// @Summary Create a static Pages project
// @Description Create a static Pages project with SPA fallback and optional API proxy rules.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body PagesCreateBody true "Pages project settings"
// @Success 200 {object} OperationResponse{data=PagesView}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"pages create","scope":"pages:write","effect":"write"}
// @Router /api/v1/automation/pages [post]
func createPagesProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	var body PagesCreateBody
	if err := decodeBodyFields("openflare_pages_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	item, err := cppages.CreateProject(ctx, cppages.Input{
		OwnerUserID:        actor.userID,
		Name:               body.Name,
		Slug:               body.Slug,
		Description:        body.Description,
		Enabled:            enabled,
		SPAFallbackEnabled: body.SpaFallbackEnabled,
		SPAFallbackPath:    body.SpaFallbackPath,
		APIProxyEnabled:    body.APIProxyEnabled,
		APIProxyPath:       body.APIProxyPath,
		APIProxyPass:       body.APIProxyPass,
		APIProxyRewrite:    body.APIProxyRewrite,
		RootDir:            body.RootDir,
		EntryFile:          body.EntryFile,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "create pages project", err)
	}
	return item, nil
}

// @ID openflare_pages_update
// @Summary Update a static Pages project
// @Description Partially update static Pages configuration; omitted fields preserve existing values.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param body body PagesUpdateBody true "Updated Pages settings"
// @Success 200 {object} OperationResponse{data=PagesView}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages update","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id} [patch]
func updatePagesProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PagesUpdateBody
	if err := decodeBodyFields("openflare_pages_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	existing, err := cppages.GetProject(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get pages project", err)
	}
	merged := cppages.Input{
		OwnerUserID:        actor.userID,
		Name:               existing.Name,
		Slug:               existing.Slug,
		Description:        existing.Description,
		Enabled:            existing.Enabled,
		SPAFallbackEnabled: existing.SPAFallbackEnabled,
		SPAFallbackPath:    existing.SPAFallbackPath,
		APIProxyEnabled:    existing.APIProxyEnabled,
		APIProxyPath:       existing.APIProxyPath,
		APIProxyPass:       existing.APIProxyPass,
		APIProxyRewrite:    existing.APIProxyRewrite,
		RootDir:            existing.RootDir,
		EntryFile:          existing.EntryFile,
	}
	if body.Name != nil {
		merged.Name = *body.Name
	}
	if body.Slug != nil {
		merged.Slug = *body.Slug
	}
	if body.Description != nil {
		merged.Description = *body.Description
	}
	if body.Enabled != nil {
		merged.Enabled = *body.Enabled
	}
	if body.SpaFallbackEnabled != nil {
		merged.SPAFallbackEnabled = *body.SpaFallbackEnabled
	}
	if body.SpaFallbackPath != nil {
		merged.SPAFallbackPath = *body.SpaFallbackPath
	}
	if body.APIProxyEnabled != nil {
		merged.APIProxyEnabled = *body.APIProxyEnabled
	}
	if body.APIProxyPath != nil {
		merged.APIProxyPath = *body.APIProxyPath
	}
	if body.APIProxyPass != nil {
		merged.APIProxyPass = *body.APIProxyPass
	}
	if body.APIProxyRewrite != nil {
		merged.APIProxyRewrite = *body.APIProxyRewrite
	}
	if body.RootDir != nil {
		merged.RootDir = *body.RootDir
	}
	if body.EntryFile != nil {
		merged.EntryFile = *body.EntryFile
	}
	item, err := cppages.UpdateProject(ctx, id, merged)
	if err != nil {
		return nil, resourceFailure(ctx, "update pages project", err)
	}
	return item, nil
}

// @ID openflare_pages_delete
// @Summary Delete a static Pages project
// @Description Delete an unbound static Pages project and clean up its deployment artifacts.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Success 200 {object} OperationResponse{data=PagesProjectDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages delete","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id} [delete]
func deletePagesProject(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cppages.DeleteProject(ctx, id, cpsite.CountRoutesByPagesProject); err != nil {
		return nil, resourceFailure(ctx, "delete pages project", err)
	}
	return PagesProjectDeleted{ProjectID: decimalID(id), State: stateDeleted}, nil
}

// @ID openflare_pages_source_get
// @Summary Get Pages project auto-sync source configuration
// @Description Return the configured remote URL or GitHub Release synchronization source for a Pages project.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Success 200 {object} OperationResponse{data=PagesSourceView}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"pages source-get","scope":"pages:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/source [get]
func getPagesSource(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cppages.GetSource(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get pages source", err)
	}
	return view, nil
}

// @ID openflare_pages_source_update
// @Summary Configure Pages project auto-sync source
// @Description Save remote URL or GitHub Release synchronization settings for a Pages project.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param body body PagesSourceBody true "Source synchronization configuration"
// @Success 200 {object} OperationResponse{data=PagesSourceUpdateResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages source-update","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/source [patch]
func updatePagesSource(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PagesSourceBody
	if err := decodeBodyFields("openflare_pages_source_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	res, err := cppages.UpdateSourceAs(ctx, id, cppages.SourceUpdateInput{
		SourceType:           strings.TrimSpace(body.SourceType),
		RemoteURL:            strings.TrimSpace(body.RemoteURL),
		AllowInsecure:        body.AllowInsecure,
		RepositoryURL:        strings.TrimSpace(body.RepositoryURL),
		ReleaseSelector:      strings.TrimSpace(body.ReleaseSelector),
		ReleaseTag:           strings.TrimSpace(body.ReleaseTag),
		AssetName:            strings.TrimSpace(body.AssetName),
		AutoUpdateEnabled:    body.AutoUpdateEnabled,
		CheckIntervalMinutes: body.CheckIntervalMinutes,
	}, actor.username)
	if err != nil {
		return nil, resourceFailure(ctx, "update pages source", err)
	}
	return res, nil
}

// @ID openflare_pages_source_delete
// @Summary Remove Pages project auto-sync source
// @Description Clear the configured remote synchronization source from a static Pages project.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Success 200 {object} OperationResponse{data=PagesSourceView}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"pages source-delete","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/source [delete]
func deletePagesSource(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cppages.DeleteSource(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "delete pages source", err)
	}
	return view, nil
}

// @ID openflare_pages_source_action
// @Summary Trigger check or sync for a Pages source
// @Description Dispatch an asynchronous check or synchronization task for a configured Pages source.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param body body PagesSourceActionBody true "Source action parameters"
// @Success 200 {object} OperationResponse{data=PagesSourceActionReceipt}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages source-action","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/source/action [post]
func dispatchPagesSourceAction(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PagesSourceActionBody
	if err := decodeBodyFields("openflare_pages_source_action", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	receipt, err := cppages.DispatchSourceAction(ctx, id, strings.TrimSpace(body.Action), actor.username, strings.TrimSpace(body.ConfirmedRevision))
	if err != nil {
		return nil, resourceFailure(ctx, "dispatch pages source action", err)
	}
	return receipt, nil
}

// @ID openflare_pages_deployments_list
// @Summary List deployments of a Pages project
// @Description Return deployment versions created for a static Pages project.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Success 200 {object} OperationResponse{data=PagesDeploymentList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"pages deployments","scope":"pages:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/deployments [get]
func listPagesDeployments(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	items, err := cppages.ListProjectDeployments(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "list pages deployments", err)
	}
	return PagesDeploymentList{Results: items}, nil
}

// @ID openflare_pages_deployment_from_url
// @Summary Import a Pages deployment package from a URL
// @Description Download an archive from url and create a new deployment version for the Pages project.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param body body PagesDeploymentURLBody true "Remote archive URL"
// @Success 200 {object} OperationResponse{data=PagesDeploymentView}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages deployment-from-url","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/deployments/from-url [post]
func uploadPagesDeploymentFromURL(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PagesDeploymentURLBody
	if err := decodeBodyFields("openflare_pages_deployment_from_url", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cppages.UploadDeploymentFromURL(ctx, id, strings.TrimSpace(body.URL), actor.username)
	if err != nil {
		return nil, resourceFailure(ctx, "upload pages deployment from url", err)
	}
	return item, nil
}

// @ID openflare_pages_deployment_activate
// @Summary Activate a static Pages deployment
// @Description Promote a historical Pages deployment revision as active and refresh edge distribution.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param deployment_id path string true "Decimal deployment ID"
// @Success 200 {object} OperationResponse{data=PagesView}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages deployment-activate","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"},"deployment_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/deployments/{deployment_id}/activate [post]
func activatePagesDeployment(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deploymentID, err := recordID(input, "deployment_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cppages.ActivateDeploymentAs(ctx, projectID, deploymentID, actor.username)
	if err != nil {
		return nil, resourceFailure(ctx, "activate pages deployment", err)
	}
	return view, nil
}

// @ID openflare_pages_deployment_delete
// @Summary Delete a static Pages deployment
// @Description Delete a non-active historical deployment version from a static Pages project.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param deployment_id path string true "Decimal deployment ID"
// @Success 200 {object} OperationResponse{data=PagesDeploymentDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages deployment-delete","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"},"deployment_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/deployments/{deployment_id} [delete]
func deletePagesDeployment(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deploymentID, err := recordID(input, "deployment_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cppages.DeleteDeployment(ctx, projectID, deploymentID); err != nil {
		return nil, resourceFailure(ctx, "delete pages deployment", err)
	}
	return PagesDeploymentDeleted{
		ProjectID:    decimalID(projectID),
		DeploymentID: decimalID(deploymentID),
		State:        stateDeleted,
	}, nil
}

// @ID openflare_pages_deployment_files
// @Summary List files inside a static Pages deployment
// @Description Return extracted file paths, sizes, and checksums for one Pages deployment.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param deployment_id path string true "Decimal deployment ID"
// @Success 200 {object} OperationResponse{data=PagesDeploymentFileList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"pages deployment-files","scope":"pages:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"},"deployment_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/deployments/{deployment_id}/files [get]
func listPagesDeploymentFiles(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deploymentID, err := recordID(input, "deployment_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deployments, err := cppages.ListProjectDeployments(ctx, projectID)
	if err != nil {
		return nil, resourceFailure(ctx, "list pages deployments", err)
	}
	if !slices.ContainsFunc(deployments, func(d cppages.DeploymentView) bool { return d.ID == deploymentID }) {
		return nil, &operationError{404, errCodeNotFound, "The requested deployment record does not exist in this project."}
	}
	files, err := cppages.ListDeploymentFiles(ctx, deploymentID)
	if err != nil {
		return nil, resourceFailure(ctx, "list pages deployment files", err)
	}
	return PagesDeploymentFileList{Results: files}, nil
}
