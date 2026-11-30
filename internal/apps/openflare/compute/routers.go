// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package compute

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Rain-kl/Wavelet/internal/apps/oauth"
	"github.com/Rain-kl/Wavelet/internal/apps/upload"
	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/computepackage"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/internal/shared/httpx"
	"github.com/Rain-kl/Wavelet/internal/shared/response"
	"github.com/Rain-kl/Wavelet/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"gorm.io/gorm"
)

type projectInput struct {
	Name string `json:"name" binding:"required"`
}

type releaseTarget struct {
	DeploymentID   uint    `json:"deployment_id"`
	IntentRevision *uint64 `json:"intent_revision" binding:"required"`
}

type listQuery struct {
	Before uint `form:"before"`
	Limit  int  `form:"limit" binding:"min=0,max=100"`
}

// CreateProjectHandler creates a function project.
// @Summary 创建边缘计算项目
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param body body projectInput true "项目名称"
// @Success 200 {object} response.Any{data=model.ComputeProject}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute [post]
func CreateProjectHandler(c *gin.Context) {
	var input projectInput
	if c.ShouldBindJSON(&input) != nil {
		response.AbortBadRequest(c, errInvalidName.Error())
		return
	}
	project, err := createProject(c.Request.Context(), input.Name)
	respond(c, project, err)
}

// ListProjectsHandler lists projects in reverse creation order.
// @Summary 列出边缘计算项目
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param before query int false "返回 ID 小于该值的项目"
// @Param limit query int false "返回数量，默认 50，最大 100"
// @Success 200 {object} response.Any{data=[]model.ComputeProject}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute [get]
func ListProjectsHandler(c *gin.Context) {
	query, ok := bindListQuery(c)
	if !ok {
		return
	}
	projects, err := repository.ListComputeProjects(db.WithPrimaryReads(c.Request.Context()), query.Before, query.Limit)
	respond(c, projects, err)
}

// ListDeploymentsHandler lists immutable deployment history and preparation status.
// @Summary 列出项目部署及准备状态
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param before query int false "返回 ID 小于该值的部署"
// @Param limit query int false "返回数量，默认 50，最大 100"
// @Success 200 {object} response.Any{data=[]model.ComputeDeploymentView}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/deployments [get]
func ListDeploymentsHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	query, ok := bindListQuery(c)
	if !ok {
		return
	}
	ctx := db.WithPrimaryReads(c.Request.Context())
	if _, err := repository.GetComputeProject(ctx, id); err != nil {
		respond(c, nil, err)
		return
	}
	deployments, err := repository.ListComputeDeployments(ctx, id, query.Before, query.Limit)
	respond(c, deployments, err)
}

// UploadDeploymentHandler ingests an immutable deployment package.
// @Summary 上传边缘计算部署包
// @Tags openflare-compute
// @Accept multipart/form-data
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param executor_node_id formData int false "执行节点的数字 ID，与 placement 二选一"
// @Param placement formData string false "ComputePlacement JSON，与 executor_node_id 二选一"
// @Param file formData file true "OpenFlare 函数部署包，最多 8 MiB"
// @Success 200 {object} response.Any{data=model.ComputeDeployment}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/deployments [post]
func UploadDeploymentHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	const multipartAllowance = 64 << 10
	const multipartMemory = 256 << 10
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, computepackage.MaxPackageBytes+multipartAllowance)
	if err := c.Request.ParseMultipartForm(multipartMemory); err != nil {
		response.AbortBadRequest(c, errInvalidPackage.Error())
		return
	}
	defer func() {
		if err := c.Request.MultipartForm.RemoveAll(); err != nil {
			logger.WarnF(c.Request.Context(), "remove temporary compute upload: %v", err)
		}
	}()
	files := c.Request.MultipartForm.File["file"]
	if len(files) != 1 || len(c.Request.MultipartForm.File) != 1 {
		response.AbortBadRequest(c, errInvalidPackage.Error())
		return
	}
	nodeID, placement, err := bindExecutorSelection(c.Request.MultipartForm.Value)
	if err != nil {
		respond(c, nil, err)
		return
	}
	file, err := files[0].Open()
	if err != nil {
		respond(c, nil, err)
		return
	}
	defer func() { _ = file.Close() }()
	user, ok := oauth.GetFromContext[*model.User](c, oauth.UserObjKey)
	if !ok || user == nil {
		response.AbortUnauthorized(c, "computeOperatorRequired")
		return
	}
	deployment, err := ingestDeployment(c.Request.Context(), id, nodeID, placement, user.ID, file, files[0].Size)
	respond(c, deployment, err)
}

func bindExecutorSelection(values map[string][]string) (uint, *model.ComputePlacement, error) {
	nodes, policies := values["executor_node_id"], values["placement"]
	if len(nodes) == 1 && len(policies) == 0 {
		nodeID, err := httpx.ParseUint(nodes[0])
		if err != nil || nodeID == 0 {
			return 0, nil, errInvalidNode
		}
		return nodeID, nil, nil
	}
	const maxPolicyBytes = 2048
	if len(nodes) != 0 || len(policies) != 1 || len(policies[0]) > maxPolicyBytes || !json.Valid([]byte(policies[0])) {
		return 0, nil, errInvalidPlacement
	}
	var policy model.ComputePlacement
	decoder := json.NewDecoder(strings.NewReader(policies[0]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil || binding.Validator.ValidateStruct(&policy) != nil {
		return 0, nil, errInvalidPlacement
	}
	policy.NetworkGroup = strings.TrimSpace(policy.NetworkGroup)
	if policy.RequiredReady() > policy.ReplicaCount() || (policy.ReplicaCount() > 1 && policy.NodeType != model.OpenFlareComputeNodeType) ||
		(len(policy.ExecutorNodeIDs) != 0 && policy.Replicas != 0 && int(policy.Replicas) != len(policy.ExecutorNodeIDs)) {
		return 0, nil, errInvalidPlacement
	}
	return 0, &policy, nil
}

// PrepareHandler starts a new preparation or returns the existing pending intent.
// @Summary 准备边缘计算部署
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param body body releaseTarget true "部署 ID 和当前发布意图修订号"
// @Success 200 {object} response.Any{data=model.ComputeProject}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/prepare [post]
func PrepareHandler(c *gin.Context) { updateRelease(c, "prepare") }

// ActivateHandler activates the current intent only with a fresh readiness lease.
// @Summary 激活已就绪的边缘计算部署
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param body body releaseTarget true "部署 ID 和准备成功后返回的意图修订号"
// @Success 200 {object} response.Any{data=model.ComputeProject}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/activate [post]
func ActivateHandler(c *gin.Context) { updateRelease(c, "activate") }

// RevokeHandler clears the active and pending assignments.
// @Summary 撤销边缘计算项目的部署
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param body body releaseTarget true "当前发布意图修订号"
// @Success 200 {object} response.Any{data=model.ComputeProject}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/revoke [post]
func RevokeHandler(c *gin.Context) { updateRelease(c, "revoke") }

func updateRelease(c *gin.Context, action string) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var target releaseTarget
	if c.ShouldBindJSON(&target) != nil || (action != "revoke" && target.DeploymentID == 0) {
		response.AbortBadRequest(c, "invalidComputeReleaseTarget")
		return
	}
	project, err := changeRelease(c.Request.Context(), id, target.DeploymentID, *target.IntentRevision, action)
	respond(c, project, err)
}

func bindListQuery(c *gin.Context) (listQuery, bool) {
	query := listQuery{Limit: 50}
	if c.ShouldBindQuery(&query) != nil || query.Limit == 0 {
		response.AbortBadRequest(c, "invalidComputeListQuery")
		return query, false
	}
	return query, true
}

func respond(c *gin.Context, data any, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, response.OK(data))
	case errors.Is(err, errInvalidName), errors.Is(err, errInvalidNode), errors.Is(err, errInvalidPlacement):
		response.AbortBadRequest(c, err.Error())
	case errors.Is(err, errInvalidPackage):
		response.AbortBadRequest(c, errInvalidPackage.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		response.AbortNotFound(c, "computeResourceNotFound")
	case errors.Is(err, repository.ErrComputeIntentChanged):
		response.AbortConflict(c, "computeIntentChanged")
	case errors.Is(err, repository.ErrComputeNotReady):
		response.AbortConflict(c, "computeDeploymentNotReady")
	case errors.Is(err, repository.ErrComputeCapacityUnavailable):
		response.AbortConflict(c, "computeCapacityUnavailable")
	case errors.Is(err, upload.ErrIngestStorageReadOnly):
		response.AbortConflict(c, "computeStorageReadOnly")
	default:
		logger.ErrorF(c.Request.Context(), "compute operation %s: %v", c.FullPath(), err)
		response.AbortInternal(c, "computeOperationFailed")
	}
}
