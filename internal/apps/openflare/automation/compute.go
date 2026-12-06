// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/orchestrator"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/redis/go-redis/v9"
)

const (
	defaultComputeListLimit     = cpcompute.DefaultListLimit
	defaultComputeMetricsHours  = 24
	computeLogPollGraceDuration = 100 * time.Millisecond
)

// ComputeProject aliases cpcompute.Project for Swagger documentation resolution.
type ComputeProject = cpcompute.Project

// ComputeDeployment aliases cpcompute.Deployment for Swagger documentation resolution.
type ComputeDeployment = cpcompute.Deployment

// ComputeDeploymentView aliases cpcompute.DeploymentView for Swagger documentation resolution.
type ComputeDeploymentView = cpcompute.DeploymentView

// ComputeMetricBucket aliases analytics.ComputeMetricBucket for Swagger documentation resolution.
type ComputeMetricBucket = analytics.ComputeMetricBucket

// ComputeProjectList wraps matching Compute projects.
type ComputeProjectList struct {
	Results []ComputeProject `json:"results"`
}

// ComputeProjectDeleted confirms deletion of an unbound Compute project.
type ComputeProjectDeleted struct {
	ProjectID string `json:"project_id"`
	State     string `json:"state"`
}

// ComputeDeploymentList wraps deployments for a Compute project.
type ComputeDeploymentList struct {
	Results []ComputeDeploymentView `json:"results"`
}

// ComputeMetricList wraps aggregated Compute execution metrics buckets.
type ComputeMetricList struct {
	Hours   int                   `json:"hours"`
	Results []ComputeMetricBucket `json:"results"`
}

// ComputeRuntimeLogsSnapshot captures a bounded window of live Compute guest output.
type ComputeRuntimeLogsSnapshot struct {
	ProjectID string   `json:"project_id"`
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
	TimedOut  bool     `json:"timed_out"`
}

// ComputeProjectBody creates or renames a Compute project.
type ComputeProjectBody struct {
	// Application name (1 to 128 characters).
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
}

// ComputeDeploymentImportBody defines remote artifact ingestion for a Compute deployment.
type ComputeDeploymentImportBody struct {
	// Artifact source kind: url or github_release.
	Source string `json:"source" binding:"required" enums:"url,github_release"`
	// Public HTTPS package URL when source is url.
	URL string `json:"url,omitempty" maxLength:"4096"`
	// GitHub repository (owner/repo) when source is github_release.
	Repository string `json:"repository,omitempty" maxLength:"255"`
	// Optional release tag when source is github_release; omit to select latest release.
	Tag string `json:"tag,omitempty" maxLength:"128"`
	// Exact release asset filename when source is github_release.
	Asset string `json:"asset,omitempty" maxLength:"255"`
}

// ComputeDeployBody deploys a package revision to a regional target.
type ComputeDeployBody struct {
	// Deployment record ID to publish.
	DeploymentID string `json:"deployment_id" binding:"required" pattern:"^[1-9][0-9]{0,18}$"`
	// Target execution region ID (defaults to 0 for the main region).
	RegionID string `json:"region_id,omitempty" pattern:"^(0|[1-9][0-9]{0,18})$"`
	// Expected current project intent_revision for optimistic concurrency control.
	IntentRevision string `json:"intent_revision" binding:"required" pattern:"^(0|[1-9][0-9]{0,18})$"`
	// Optional explicit executor compute node record IDs (at most 256).
	ExecutorNodeIDs []string `json:"executor_node_ids,omitempty" maxItems:"256"`
}

// ComputeRevokeBody revokes all published deployments for a Compute project.
type ComputeRevokeBody struct {
	// Expected current project intent_revision for optimistic concurrency control.
	IntentRevision string `json:"intent_revision" binding:"required" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

// ComputeRuntimeBody changes lifecycle state of a deployed Compute project.
type ComputeRuntimeBody struct {
	// Expected current project intent_revision for optimistic concurrency control.
	IntentRevision string `json:"intent_revision" binding:"required" pattern:"^(0|[1-9][0-9]{0,18})$"`
	// Runtime lifecycle action: start, stop, or restart.
	Action string `json:"action" binding:"required" enums:"start,stop,restart"`
}

func registerComputeBindings(handlers map[string]operationFunc) {
	handlers["openflare_compute_list"] = listComputeProjects
	handlers["openflare_compute_get"] = getComputeProject
	handlers["openflare_compute_create"] = createComputeProject
	handlers["openflare_compute_rename"] = renameComputeProject
	handlers["openflare_compute_delete"] = deleteComputeProject
	handlers["openflare_compute_deployments_list"] = listComputeDeployments
	handlers["openflare_compute_deployment_get"] = getComputeDeployment
	handlers["openflare_compute_deployment_create"] = createComputeDeployment
	handlers["openflare_compute_deploy"] = deployComputeProject
	handlers["openflare_compute_revoke"] = revokeComputeProject
	handlers["openflare_compute_runtime"] = changeComputeRuntime
	handlers["openflare_compute_metrics"] = queryComputeMetrics
	handlers["openflare_compute_runtime_logs"] = snapshotComputeRuntimeLogs
}

func parseUint64Field(raw, name string) (uint64, error) {
	parsed, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, errors.New(name + " must be a non-negative integer")
	}
	return parsed, nil
}

// @ID openflare_compute_list
// @Summary List Edge Compute projects
// @Description List Edge Compute applications with optional filtering and sorting.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param before query integer false "Return projects with ID smaller than this cursor" minimum(1)
// @Param limit query integer false "Maximum projects to return (1-100)" minimum(1) maximum(100) default(50)
// @Param offset query integer false "Matching records to skip" minimum(0) default(0)
// @Param search query string false "Substring match on project name" maxlength(128)
// @Param status query string false "Deployment state filter" Enums(configured,stopped,unpublished)
// @Param sort query string false "Sort order" Enums(updated,name,created)
// @Success 200 {object} OperationResponse{data=ComputeProjectList}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"compute list","scope":"compute:read","effect":"read"}
// @Router /api/v1/automation/compute [get]
func listComputeProjects(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	before, err := optionalRecordID(input, "before")
	if err != nil {
		return nil, invalidArguments(err)
	}
	limit := inputInt(input, "limit")
	if limit <= 0 {
		limit = defaultComputeListLimit
	}
	offset := inputInt(input, "offset")
	var beforeID uint
	if before != nil {
		beforeID = *before
	}
	if beforeID > 0 && (offset > 0 || input["sort"] == stateUpdated || input["sort"] == "name") {
		return nil, invalidArguments(errors.New("before cursor cannot be combined with offset or updated/name sort"))
	}
	projects, err := cpcompute.ListProjects(ctx, cpcompute.ProjectListFilter{
		Before: beforeID,
		Limit:  limit,
		Offset: offset,
		Search: input["search"],
		Status: input["status"],
		Sort:   input["sort"],
	})
	if err != nil {
		return nil, resourceFailure(ctx, "list compute projects", err)
	}
	return ComputeProjectList{Results: projects}, nil
}

// @ID openflare_compute_get
// @Summary Get an Edge Compute project
// @Description Return a Compute project and its regional deployment targets.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Success 200 {object} OperationResponse{data=ComputeProject}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"compute get","scope":"compute:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id} [get]
func getComputeProject(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	project, err := cpcompute.GetProject(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get compute project", err)
	}
	return project, nil
}

// @ID openflare_compute_create
// @Summary Create an Edge Compute project
// @Description Create a new Edge Compute application container ready for package ingestion.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body ComputeProjectBody true "Compute project attributes"
// @Success 200 {object} OperationResponse{data=ComputeProject}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"compute create","scope":"compute:write","effect":"write"}
// @Router /api/v1/automation/compute [post]
func createComputeProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	var body ComputeProjectBody
	if err := decodeBodyFields("openflare_compute_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	project, err := cpcompute.CreateProject(ctx, actor.userID, body.Name)
	if err != nil {
		return nil, resourceFailure(ctx, "create compute project", err)
	}
	return project, nil
}

// @ID openflare_compute_rename
// @Summary Rename an Edge Compute project
// @Description Update the display name of an Edge Compute project owned by the operator.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param body body ComputeProjectBody true "Updated project name"
// @Success 200 {object} OperationResponse{data=ComputeProject}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"compute rename","scope":"compute:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id} [patch]
func renameComputeProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body ComputeProjectBody
	if err := decodeBodyFields("openflare_compute_rename", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	project, err := cpcompute.RenameProject(ctx, actor.userID, id, body.Name)
	if err != nil {
		return nil, resourceFailure(ctx, "rename compute project", err)
	}
	return project, nil
}

// @ID openflare_compute_delete
// @Summary Delete an Edge Compute project
// @Description Delete an Edge Compute project that has no bound site routes and clean up its deployments.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Success 200 {object} OperationResponse{data=ComputeProjectDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"compute delete","scope":"compute:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id} [delete]
func deleteComputeProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := orchestrator.DeleteComputeProject(ctx, actor.userID, id); err != nil {
		return nil, resourceFailure(ctx, "delete compute project", err)
	}
	return ComputeProjectDeleted{ProjectID: decimalID(id), State: stateDeleted}, nil
}

// @ID openflare_compute_deployments_list
// @Summary List Edge Compute deployments
// @Description List immutable deployment revisions and live replica preparation statuses for a Compute project.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param before query integer false "Return deployments with ID smaller than this cursor" minimum(1)
// @Param limit query integer false "Maximum deployments to return (1-100)" minimum(1) maximum(100) default(50)
// @Success 200 {object} OperationResponse{data=ComputeDeploymentList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"compute deployments","scope":"compute:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/deployments [get]
func listComputeDeployments(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	before, err := optionalRecordID(input, "before")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var beforeID uint
	if before != nil {
		beforeID = *before
	}
	limit := inputInt(input, "limit")
	if limit <= 0 {
		limit = defaultComputeListLimit
	}
	if _, err := cpcompute.GetProject(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "get compute project", err)
	}
	deployments, err := cpcompute.ListDeployments(ctx, id, beforeID, limit)
	if err != nil {
		return nil, resourceFailure(ctx, "list compute deployments", err)
	}
	return ComputeDeploymentList{Results: deployments}, nil
}

// @ID openflare_compute_deployment_get
// @Summary Get an Edge Compute deployment revision
// @Description Read a specific Compute deployment and its executor replica statuses.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param deployment_id path string true "Decimal deployment ID"
// @Success 200 {object} OperationResponse{data=ComputeDeploymentView}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"compute deployment-get","scope":"compute:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"},"deployment_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/deployments/{deployment_id} [get]
func getComputeDeployment(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deploymentID, err := recordID(input, "deployment_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deployment, err := cpcompute.GetDeploymentView(ctx, projectID, deploymentID)
	if err != nil {
		return nil, resourceFailure(ctx, "get compute deployment", err)
	}
	return deployment, nil
}

// @ID openflare_compute_deployment_create
// @Summary Import a Compute deployment package from URL or GitHub Release
// @Description Ingest an immutable WASI HTTP package or archive into a Compute project from an HTTPS URL or GitHub Release asset.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param body body ComputeDeploymentImportBody true "Remote package source parameters"
// @Success 200 {object} OperationResponse{data=ComputeDeployment}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"compute deployment-create","scope":"compute:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/deployments [post]
func createComputeDeployment(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body ComputeDeploymentImportBody
	if err := decodeBodyFields("openflare_compute_deployment_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	source := cpcompute.DeploymentSource{
		Kind:       strings.TrimSpace(body.Source),
		URL:        strings.TrimSpace(body.URL),
		Repository: strings.TrimSpace(body.Repository),
		Tag:        strings.TrimSpace(body.Tag),
		Asset:      strings.TrimSpace(body.Asset),
	}
	switch source.Kind {
	case cpcompute.SourceURL:
		if source.URL == "" || source.Repository != "" || source.Tag != "" || source.Asset != "" {
			return nil, invalidArguments(cpcompute.ErrInvalidSource)
		}
	case cpcompute.SourceGitHub:
		if source.URL != "" || source.Repository == "" || source.Asset == "" {
			return nil, invalidArguments(cpcompute.ErrInvalidSource)
		}
	default:
		return nil, invalidArguments(cpcompute.ErrInvalidSource)
	}
	deployment, err := cpcompute.IngestDeployment(ctx, projectID, actor.userID, source)
	if err != nil {
		return nil, resourceFailure(ctx, "ingest compute deployment", err)
	}
	return deployment, nil
}

// @ID openflare_compute_deploy
// @Summary Deploy a Compute package revision to a region
// @Description Bind an ingested Compute deployment to an execution region and optional node subset.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param body body ComputeDeployBody true "Deployment target and optimistic revision"
// @Success 200 {object} OperationResponse{data=ComputeProject}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"compute deploy","scope":"compute:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/deploy [post]
func deployComputeProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body ComputeDeployBody
	if err := decodeBodyFields("openflare_compute_deploy", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	deploymentID, err := recordID(map[string]string{"deployment_id": body.DeploymentID}, "deployment_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	regionPtr, err := optionalRecordID(map[string]string{"region_id": body.RegionID}, "region_id")
	if err != nil {
		if strings.TrimSpace(body.RegionID) == "0" {
			zero := uint(0)
			regionPtr = &zero
		} else {
			return nil, invalidArguments(err)
		}
	}
	var regionID uint
	if regionPtr != nil {
		regionID = *regionPtr
	}
	revision, err := parseUint64Field(body.IntentRevision, "intent_revision")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var executorNodes *[]uint
	if body.ExecutorNodeIDs != nil {
		ids, err := parseRecordIDList(body.ExecutorNodeIDs, "executor_node_ids must contain positive decimal node record IDs")
		if err != nil {
			return nil, invalidArguments(err)
		}
		executorNodes = &ids
	}
	project, err := cpcompute.DeployTarget(ctx, actor.userID, projectID, cpcompute.DeployTargetInput{
		DeploymentID:    deploymentID,
		RegionID:        regionID,
		IntentRevision:  revision,
		ExecutorNodeIDs: executorNodes,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "deploy compute project", err)
	}
	return project, nil
}

// @ID openflare_compute_revoke
// @Summary Revoke a Compute project release
// @Description Remove published execution targets from a Compute project at the expected intent_revision.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param body body ComputeRevokeBody true "Optimistic intent_revision check"
// @Success 200 {object} OperationResponse{data=ComputeProject}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"compute revoke","scope":"compute:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/revoke [post]
func revokeComputeProject(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body ComputeRevokeBody
	if err := decodeBodyFields("openflare_compute_revoke", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	revision, err := parseUint64Field(body.IntentRevision, "intent_revision")
	if err != nil {
		return nil, invalidArguments(err)
	}
	project, err := cpcompute.RevokeProject(ctx, actor.userID, projectID, revision)
	if err != nil {
		return nil, resourceFailure(ctx, "revoke compute project", err)
	}
	return project, nil
}

// @ID openflare_compute_runtime
// @Summary Control Compute project runtime lifecycle
// @Description Start, stop, or restart all active execution targets for a Compute project.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param body body ComputeRuntimeBody true "Lifecycle action and expected revision"
// @Success 200 {object} OperationResponse{data=ComputeProject}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"compute runtime","scope":"compute:write","effect":"write","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/runtime [post]
func changeComputeRuntime(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body ComputeRuntimeBody
	if err := decodeBodyFields("openflare_compute_runtime", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	revision, err := parseUint64Field(body.IntentRevision, "intent_revision")
	if err != nil {
		return nil, invalidArguments(err)
	}
	project, err := cpcompute.ChangeRuntime(ctx, actor.userID, projectID, cpcompute.RuntimeInput{
		IntentRevision: revision,
		Action:         strings.TrimSpace(body.Action),
	})
	if err != nil {
		return nil, resourceFailure(ctx, "change compute runtime", err)
	}
	return project, nil
}

// @ID openflare_compute_metrics
// @Summary Query Compute execution metrics
// @Description Return time-bucketed execution counts, failures, CPU time, and elapsed time for a Compute project.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param hours query integer false "Aggregation window in hours (1, 24, or 168)" Enums(1,24,168) default(24)
// @Param deployment_id query string false "Optional decimal deployment ID filter"
// @Param node_id query string false "Optional executor node public identifier filter" maxlength(100)
// @Success 200 {object} OperationResponse{data=ComputeMetricList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"compute metrics","scope":"compute:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"},"deployment_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/metrics [get]
func queryComputeMetrics(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deploymentPtr, err := optionalRecordID(input, "deployment_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var deploymentID uint
	if deploymentPtr != nil {
		deploymentID = *deploymentPtr
	}
	hours := inputInt(input, "hours")
	if hours == 0 {
		hours = defaultComputeMetricsHours
	}
	buckets, err := cpcompute.QueryMetrics(ctx, projectID, cpcompute.MetricQuery{
		Hours:        hours,
		DeploymentID: deploymentID,
		NodeID:       strings.TrimSpace(input["node_id"]),
	})
	if err != nil {
		return nil, resourceFailure(ctx, "query compute metrics", err)
	}
	return ComputeMetricList{Hours: hours, Results: buckets}, nil
}

// @ID openflare_compute_runtime_logs
// @Summary Snapshot live Compute runtime logs
// @Description Subscribe to live guest stdout/stderr events for a Compute project over a bounded capture window.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param project_id path string true "Decimal Compute project ID"
// @Param duration_seconds query integer false "Bounded capture window in seconds (1-10)" minimum(1) maximum(10) default(2)
// @Param max_lines query integer false "Maximum log lines to capture (1-200)" minimum(1) maximum(200) default(50)
// @Success 200 {object} OperationResponse{data=ComputeRuntimeLogsSnapshot}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"compute runtime-logs","scope":"compute:read","effect":"read","parameters":{"project_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/compute/{project_id}/runtime-logs [get]
func snapshotComputeRuntimeLogs(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	projectID, err := recordID(input, "project_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	project, err := cpcompute.GetProject(ctx, projectID)
	if err != nil {
		return nil, resourceFailure(ctx, "get compute project", err)
	}
	if project.OwnerUserID != actor.userID {
		return nil, resourceFailure(ctx, "get compute project", cpcompute.ErrNotFound)
	}
	local, remote, unsubscribe, err := cpcompute.SubscribeRuntimeLogs(ctx, projectID)
	if err != nil {
		return nil, resourceFailure(ctx, "subscribe compute runtime logs", err)
	}
	defer unsubscribe()
	durationSec := inputInt(input, "duration_seconds")
	if durationSec <= 0 {
		durationSec = defaultRuntimeLogDurationSeconds
	}
	if durationSec > maxRuntimeLogDurationSeconds {
		durationSec = maxRuntimeLogDurationSeconds
	}
	maxLines := inputInt(input, "max_lines")
	if maxLines <= 0 {
		maxLines = defaultRuntimeLogMaxLines
	}
	if maxLines > maxRuntimeLogMaxLines {
		maxLines = maxRuntimeLogMaxLines
	}
	lines, truncated, timedOut := captureComputeLogLines(ctx, local, remote, time.Duration(durationSec)*time.Second+computeLogPollGraceDuration, maxLines)
	return ComputeRuntimeLogsSnapshot{
		ProjectID: decimalID(projectID),
		Lines:     lines,
		Truncated: truncated,
		TimedOut:  timedOut,
	}, nil
}

func captureComputeLogLines(ctx context.Context, local <-chan string, remote <-chan *redis.Message, window time.Duration, maxLines int) ([]string, bool, bool) {
	timer := time.NewTimer(window)
	defer timer.Stop()
	lines := make([]string, 0)
	appendPayload := func(payload string) bool {
		// Flatten line batches if wrapped as JSON array or preserve raw JSON event line cleanly.
		var batch []string
		if json.Unmarshal([]byte(payload), &batch) == nil && len(batch) > 0 {
			for _, item := range batch {
				lines = append(lines, item)
				if len(lines) >= maxLines {
					return true
				}
			}
			return false
		}
		lines = append(lines, payload)
		return len(lines) >= maxLines
	}
	for len(lines) < maxLines {
		select {
		case <-ctx.Done():
			return lines, false, true
		case <-timer.C:
			return lines, false, true
		case payload, ok := <-local:
			if !ok {
				return lines, false, false
			}
			if appendPayload(payload) {
				return lines, true, false
			}
		case msg, ok := <-remote:
			if !ok {
				return lines, false, false
			}
			if msg != nil && appendPayload(msg.Payload) {
				return lines, true, false
			}
		}
	}
	return lines, false, false
}
