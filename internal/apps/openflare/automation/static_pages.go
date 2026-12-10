// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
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

// PagesProjectList wraps all static Pages projects and optional single-project detail and source config.
type PagesProjectList struct {
	Results []PagesView      `json:"results"`
	Detail  *PagesView       `json:"detail,omitempty"`
	Source  *PagesSourceView `json:"source,omitempty"`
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

// PagesDeploymentActionResult confirms activation or deletion of a static Pages deployment.
type PagesDeploymentActionResult struct {
	ProjectID    string     `json:"project_id"`
	DeploymentID string     `json:"deployment_id"`
	Action       string     `json:"action"`
	Project      *PagesView `json:"project,omitempty"`
	State        string     `json:"state"`
}

// PagesSaveBody creates or partially updates a static Pages project.
type PagesSaveBody struct {
	// Optional decimal project ID; omit to create a new Pages project or supply for partial update.
	ProjectID string `json:"project_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Project display name (required on create).
	Name *string `json:"name,omitempty" minLength:"1" maxLength:"128"`
	// Unique lowercase URL slug (required on create).
	Slug *string `json:"slug,omitempty" minLength:"1" maxLength:"128"`
	// Optional description.
	Description *string `json:"description,omitempty" maxLength:"500"`
	// Enable or disable serving for this project (defaults to true on create).
	Enabled *bool `json:"enabled,omitempty"`
	// Enable SPA history fallback to spa_fallback_path on 404.
	SpaFallbackEnabled *bool `json:"spa_fallback_enabled,omitempty"`
	// SPA fallback document path relative to root_dir (for example /index.html).
	SpaFallbackPath *string `json:"spa_fallback_path,omitempty" maxLength:"255"`
	// Enable built-in API reverse proxy rewrite rule.
	APIProxyEnabled *bool `json:"api_proxy_enabled,omitempty"`
	// URL prefix path matched by the API proxy (must start with /).
	APIProxyPath *string `json:"api_proxy_path,omitempty" maxLength:"255"`
	// Target origin URL when api_proxy_enabled is true.
	APIProxyPass *string `json:"api_proxy_pass,omitempty" maxLength:"500"`
	// Path rewrite rule for proxied API requests.
	APIProxyRewrite *string `json:"api_proxy_rewrite,omitempty" maxLength:"255"`
	// Artifact subdirectory served as site root.
	RootDir *string `json:"root_dir,omitempty" maxLength:"255"`
	// Default directory index file name (defaults to index.html).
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

// PagesDeploymentActionBody activates or deletes a static Pages deployment revision.
type PagesDeploymentActionBody struct {
	// Deployment action: activate or delete.
	Action string `json:"action" binding:"required" enums:"activate,delete"`
}

func registerPagesBindings(handlers map[string]operationFunc) {
	handlers["openflare_pages_list"] = listPagesProjects
	handlers["openflare_pages_save"] = savePagesProject
	handlers["openflare_pages_delete"] = deletePagesProject
	handlers["openflare_pages_source_update"] = updatePagesSource
	handlers["openflare_pages_source_action"] = dispatchPagesSourceAction
	handlers["openflare_pages_deployments_list"] = listPagesDeployments
	handlers["openflare_pages_deployment_from_url"] = uploadPagesDeploymentFromURL
	handlers["openflare_pages_deployment_action"] = performPagesDeploymentAction
}

// @ID openflare_pages_list
// @Summary List static Pages projects or inspect one project and source
// @Description Return static Pages projects, or pass project_id for single-project detail (and set include_source=true to include auto-sync source configuration).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id query string false "Optional decimal Pages project ID for single-project detail"
// @Param include_source query boolean false "Include auto-sync source configuration when project_id is provided" default(false)
// @Success 200 {object} OperationResponse{data=PagesProjectList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"pages list","scope":"pages:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages [get]
func listPagesProjects(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	projectPtr, err := optionalRecordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if projectPtr != nil {
		return inspectPagesProject(ctx, *projectPtr, input["include_source"] == boolTrueString)
	}
	items, err := cppages.ListProjects(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list pages projects", err)
	}
	return PagesProjectList{Results: items}, nil
}

func inspectPagesProject(ctx context.Context, projectID uint, includeSource bool) (any, *operationError) {
	item, err := cppages.GetProject(ctx, projectID)
	if err != nil {
		return nil, resourceFailure(ctx, "get pages project", err)
	}
	out := PagesProjectList{Results: []PagesView{*item}, Detail: item}
	if includeSource {
		src, err := cppages.GetSource(ctx, projectID)
		if err != nil {
			return nil, resourceFailure(ctx, "get pages source", err)
		}
		out.Source = src
	}
	return out, nil
}

// @ID openflare_pages_save
// @Summary Create or partially update a static Pages project
// @Description Create a static Pages project (requiring name and slug), or supply project_id to partially update settings while preserving omitted fields.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body PagesSaveBody true "Pages project settings"
// @Success 200 {object} OperationResponse{data=PagesView}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages save","scope":"pages:write","effect":"write"}
// @Router /api/v1/automation/pages [post]
func savePagesProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	var body PagesSaveBody
	if err := decodeBodyFields("openflare_pages_save", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	if body.ProjectID != "" {
		id, err := parseBodyID(body.ProjectID, "project_id")
		if err != nil {
			return nil, invalidArguments(err)
		}
		existing, err := cppages.GetProject(ctx, id)
		if err != nil {
			return nil, resourceFailure(ctx, "get pages project", err)
		}
		merged := buildPagesInput(actor.userID, existing, body)
		item, err := cppages.UpdateProject(ctx, id, merged)
		if err != nil {
			return nil, resourceFailure(ctx, "update pages project", err)
		}
		return item, nil
	}
	if body.Name == nil || strings.TrimSpace(*body.Name) == "" || body.Slug == nil || strings.TrimSpace(*body.Slug) == "" {
		return nil, invalidArguments(errors.New("name and slug are required when creating a pages project"))
	}
	item, err := cppages.CreateProject(ctx, buildPagesInput(actor.userID, nil, body))
	if err != nil {
		return nil, resourceFailure(ctx, "create pages project", err)
	}
	return item, nil
}

func buildPagesInput(userID uint64, existing *PagesView, body PagesSaveBody) cppages.Input {
	out := cppages.Input{OwnerUserID: userID, Enabled: true}
	if existing != nil {
		out = cppages.Input{
			OwnerUserID: userID, Name: existing.Name, Slug: existing.Slug,
			Description: existing.Description, Enabled: existing.Enabled,
			SPAFallbackEnabled: existing.SPAFallbackEnabled, SPAFallbackPath: existing.SPAFallbackPath,
			APIProxyEnabled: existing.APIProxyEnabled, APIProxyPath: existing.APIProxyPath,
			APIProxyPass: existing.APIProxyPass, APIProxyRewrite: existing.APIProxyRewrite,
			RootDir: existing.RootDir, EntryFile: existing.EntryFile,
		}
	}
	applyStringPtr(&out.Name, body.Name)
	applyStringPtr(&out.Slug, body.Slug)
	applyStringPtr(&out.Description, body.Description)
	if body.Enabled != nil {
		out.Enabled = *body.Enabled
	}
	if body.SpaFallbackEnabled != nil {
		out.SPAFallbackEnabled = *body.SpaFallbackEnabled
	}
	applyStringPtr(&out.SPAFallbackPath, body.SpaFallbackPath)
	if body.APIProxyEnabled != nil {
		out.APIProxyEnabled = *body.APIProxyEnabled
	}
	applyStringPtr(&out.APIProxyPath, body.APIProxyPath)
	applyStringPtr(&out.APIProxyPass, body.APIProxyPass)
	applyStringPtr(&out.APIProxyRewrite, body.APIProxyRewrite)
	applyStringPtr(&out.RootDir, body.RootDir)
	applyStringPtr(&out.EntryFile, body.EntryFile)
	return out
}

func applyStringPtr(dst, src *string) {
	if src != nil {
		*dst = *src
	}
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

// @ID openflare_pages_deployment_action
// @Summary Activate or delete a static Pages deployment revision
// @Description Promote a historical Pages deployment revision as active (action=activate) or remove an inactive historical revision (action=delete).
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Pages project ID"
// @Param deployment_id path string true "Decimal deployment ID"
// @Param body body PagesDeploymentActionBody true "Deployment lifecycle action"
// @Success 200 {object} OperationResponse{data=PagesDeploymentActionResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"pages deployment-action","scope":"pages:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"},"deployment_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/pages/{project_id}/deployments/{deployment_id}/action [post]
func performPagesDeploymentAction(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deploymentID, err := recordID(input, "deployment_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PagesDeploymentActionBody
	if err := decodeBodyFields("openflare_pages_deployment_action", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	switch strings.TrimSpace(body.Action) {
	case "activate":
		view, err := cppages.ActivateDeploymentAs(ctx, projectID, deploymentID, actor.username)
		if err != nil {
			return nil, resourceFailure(ctx, "activate pages deployment", err)
		}
		return PagesDeploymentActionResult{
			ProjectID: decimalID(projectID), DeploymentID: decimalID(deploymentID),
			Action: "activate", Project: view, State: savedState,
		}, nil
	case "delete":
		if err := cppages.DeleteDeployment(ctx, projectID, deploymentID); err != nil {
			return nil, resourceFailure(ctx, "delete pages deployment", err)
		}
		return PagesDeploymentActionResult{
			ProjectID: decimalID(projectID), DeploymentID: decimalID(deploymentID),
			Action: "delete", State: stateDeleted,
		}, nil
	default:
		return nil, invalidArguments(errors.New("action must be activate or delete"))
	}
}
