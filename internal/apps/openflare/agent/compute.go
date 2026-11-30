// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/compute"
	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/internal/shared/httpx"
	"github.com/Rain-kl/Wavelet/internal/shared/response"
	"github.com/Rain-kl/Wavelet/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const computeKey = "compute.v1"

func describeComputeAssignments(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if !node.HasCapability(protocol.ComputeExecutorCapability) {
		return nil, nil
	}
	assignments, err := repository.ListComputeAssignments(ctx, node)
	if err != nil {
		return nil, err
	}
	resource, err := inlineResource(assignments, "")
	return map[string]configResource{computeKey: resource}, err
}

// DownloadComputePackageHandler streams the authorized immutable deployment ZIP.
// @Summary 下载已分配的边缘计算部署包
// @Tags openflare-agent
// @Produce application/zip
// @Security AgentTokenAuth
// @Param project_id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Param revision query int true "准备修订号"
// @Success 200 {file} file
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/projects/{project_id}/deployments/{deployment_id}/package [get]
func DownloadComputePackageHandler(c *gin.Context) {
	endpoint, ok := bindComputeEndpoint(c)
	if !ok {
		return
	}
	revision, err := strconv.ParseUint(c.Query("revision"), 10, 63)
	if err != nil || revision == 0 {
		response.AbortBadRequest(c, "invalidComputeRevision")
		return
	}
	opened, err := compute.OpenDeploymentPackage(c.Request.Context(), endpoint.node, endpoint.projectID, endpoint.deploymentID, revision)
	if err != nil {
		abortComputeOperation(c, err)
		return
	}
	defer func() {
		if err := opened.Body.Close(); err != nil {
			logger.WarnF(c.Request.Context(), "close compute package %d: %v", endpoint.deploymentID, err)
		}
	}()
	c.Header("Cache-Control", "private, no-store")
	c.Header("ETag", `"`+opened.Upload.Hash+`"`)
	c.DataFromReader(http.StatusOK, opened.ContentLength, "application/zip", opened.Body, nil)
}

// ClaimComputePreparationHandler fences the previous execution attempt.
// @Summary 领取指定计算部署的准备任务
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param project_id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Param body body protocol.ComputePreparationClaim true "准备修订号和上一次执行尝试编号"
// @Success 200 {object} response.Any{data=protocol.ComputePreparationAttempt}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/projects/{project_id}/deployments/{deployment_id}/claim [post]
func ClaimComputePreparationHandler(c *gin.Context) {
	endpoint, ok := bindComputeEndpoint(c)
	if !ok {
		return
	}
	var claim protocol.ComputePreparationClaim
	if c.ShouldBindJSON(&claim) != nil {
		response.AbortBadRequest(c, "invalidComputePreparationClaim")
		return
	}
	attempt, err := repository.ClaimComputePreparation(c.Request.Context(), endpoint.node, endpoint.projectID, endpoint.deploymentID, claim.Revision, *claim.PreviousAttempt)
	if err != nil {
		abortComputeOperation(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(protocol.ComputePreparationAttempt{Attempt: attempt}))
}

// ReportComputeReadinessHandler updates the current attempt's readiness lease.
// @Summary 上报边缘计算部署就绪状态
// @Tags openflare-agent
// @Accept json
// @Produce json
// @Security AgentTokenAuth
// @Param project_id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Param body body protocol.ComputeReadiness true "准备修订号、领取编号、报告序号与就绪状态"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/agent/compute/projects/{project_id}/deployments/{deployment_id}/readiness [post]
func ReportComputeReadinessHandler(c *gin.Context) {
	endpoint, ok := bindComputeEndpoint(c)
	if !ok {
		return
	}
	var status protocol.ComputeReadiness
	if c.ShouldBindJSON(&status) != nil {
		response.AbortBadRequest(c, "invalidComputeReadiness")
		return
	}
	if err := compute.ReportReadiness(c.Request.Context(), endpoint.node, endpoint.projectID, endpoint.deploymentID, status.Revision, status.Attempt, status.Sequence, *status.Ready); err != nil {
		abortComputeOperation(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

type computeEndpoint struct {
	node                    *model.OpenFlareNode
	projectID, deploymentID uint
}

func bindComputeEndpoint(c *gin.Context) (computeEndpoint, bool) {
	node, ok := NodeFromContext(c)
	if !ok {
		response.AbortUnauthorized(c, errInvalidAgentToken)
		return computeEndpoint{}, false
	}
	projectID, ok := httpx.NamedIDParam(c, "project_id")
	if !ok {
		return computeEndpoint{}, false
	}
	deploymentID, ok := httpx.NamedIDParam(c, "deployment_id")
	if !ok {
		return computeEndpoint{}, false
	}
	node, ok = requireComputeExecutor(c, node)
	return computeEndpoint{node: node, projectID: projectID, deploymentID: deploymentID}, ok
}

func requireComputeExecutor(c *gin.Context, authenticated *model.OpenFlareNode) (*model.OpenFlareNode, bool) {
	// Capability changes can arrive on a different controller instance than the preparation call.
	current, err := LoadHeartbeatNode(db.WithPrimaryReads(c.Request.Context()), authenticated)
	if abortAgentError(c, err) {
		return nil, false
	}
	if current.IsQuarantined() {
		abortAgentError(c, newAgentError(http.StatusForbidden, errNodeQuarantined))
		return nil, false
	}
	if current.Engine != enginePingora || !current.HasCapability(protocol.ComputeExecutorCapability) {
		response.AbortForbidden(c, "computeExecutorRequired")
		return nil, false
	}
	return current, true
}

func abortComputeOperation(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		response.AbortNotFound(c, "computeAssignmentNotFound")
	case errors.Is(err, repository.ErrComputeReportSuperseded):
		response.AbortConflict(c, "computeReportSuperseded")
	case errors.Is(err, repository.ErrComputeAttemptChanged):
		response.AbortConflict(c, "computeAttemptChanged")
	default:
		logger.ErrorF(c.Request.Context(), "compute agent operation %s: %v", c.FullPath(), err)
		response.AbortInternal(c, errAgentOperationFailed)
	}
}
