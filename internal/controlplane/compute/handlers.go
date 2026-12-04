// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"errors"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	maxSourceURLBytes   = 4096
	maxSourceLabelBytes = 255
	multipartAllowance  = 64 << 10
	multipartMemory     = 256 << 10
)

type projectInput struct {
	Name string `json:"name" binding:"required"`
}

type revokeTarget struct {
	IntentRevision *uint64 `json:"intent_revision" binding:"required"`
}

type runtimeInput struct {
	IntentRevision *uint64 `json:"intent_revision" binding:"required"`
	Action         string  `json:"action" binding:"required,oneof=start stop restart"`
}

type deployTargetInput struct {
	DeploymentID    uint    `json:"deployment_id" binding:"required"`
	RegionID        uint    `json:"region_id"`
	IntentRevision  *uint64 `json:"intent_revision" binding:"required"`
	ExecutorNodeIDs *[]uint `json:"executor_node_ids,omitempty" binding:"omitempty,max=256,dive,gt=0"`
}

type listQuery struct {
	Before uint `form:"before"`
	Limit  int  `form:"limit" binding:"min=0,max=100"`
}

type projectListQuery struct {
	listQuery
	Offset int    `form:"offset" binding:"min=0"`
	Search string `form:"search" binding:"max=128"`
	Status string `form:"status" binding:"omitempty,oneof=configured stopped unpublished"`
	Sort   string `form:"sort" binding:"omitempty,oneof=updated name created"`
}

// OperatorUserID resolves the authenticated operator ID or aborts with unauthorized.
func OperatorUserID(c *gin.Context) (uint64, bool) {
	user, ok := oauth.GetFromContext[*model.User](c, oauth.UserObjKey)
	if !ok || user == nil {
		response.AbortUnauthorized(c, "computeOperatorRequired")
		return 0, false
	}
	return user.ID, true
}

// CreateProjectHandler creates a function project.
// @Summary 创建边缘计算项目
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param body body projectInput true "项目名称"
// @Success 200 {object} response.Any{data=compute.Project}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute [post]
func CreateProjectHandler(c *gin.Context) {
	var input projectInput
	if c.ShouldBindJSON(&input) != nil {
		response.AbortBadRequest(c, ErrInvalidName.Error())
		return
	}
	userID, ok := OperatorUserID(c)
	if !ok {
		return
	}
	project, err := CreateProject(c.Request.Context(), userID, input.Name)
	Respond(c, project, err)
}

// ListProjectsHandler lists projects with optional search, filtering and sorting.
// @Summary 列出边缘计算项目
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param before query int false "返回 ID 小于该值的项目"
// @Param limit query int false "返回数量，默认 50，最大 100"
// @Param offset query int false "跳过匹配结果数"
// @Param search query string false "按应用名称搜索"
// @Param status query string false "部署状态" Enums(configured, stopped, unpublished)
// @Param sort query string false "排序方式" Enums(updated, name, created)
// @Success 200 {object} response.Any{data=[]compute.Project}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute [get]
func ListProjectsHandler(c *gin.Context) {
	query := projectListQuery{listQuery: listQuery{Limit: DefaultListLimit}}
	if c.ShouldBindQuery(&query) != nil || query.Limit == 0 ||
		(query.Before > 0 && (query.Offset > 0 || query.Sort == "updated" || query.Sort == "name")) {
		response.AbortBadRequest(c, "invalidComputeListQuery")
		return
	}
	projects, err := ListProjects(c.Request.Context(), ProjectListFilter{
		Before: query.Before,
		Limit:  query.Limit,
		Offset: query.Offset,
		Search: query.Search,
		Status: query.Status,
		Sort:   query.Sort,
	})
	Respond(c, projects, err)
}

// GetProjectHandler returns an application's regional deployment targets.
// @Summary 查看边缘计算项目
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any{data=compute.Project}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id} [get]
func GetProjectHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	project, err := GetProject(db.WithPrimaryReads(c.Request.Context()), id)
	Respond(c, project, err)
}

// RenameProjectHandler updates the name of a Compute project.
// @Summary 修改边缘计算应用名称
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param body body projectInput true "应用名称"
// @Success 200 {object} response.Any{data=compute.Project}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id} [patch]
func RenameProjectHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input projectInput
	if c.ShouldBindJSON(&input) != nil {
		response.AbortBadRequest(c, ErrInvalidName.Error())
		return
	}
	userID, ok := OperatorUserID(c)
	if !ok {
		return
	}
	project, err := RenameProject(c.Request.Context(), userID, id, input.Name)
	Respond(c, project, err)
}

// ListDeploymentsHandler lists immutable deployment history and replica status.
// @Summary 列出项目部署及副本状态
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param before query int false "返回 ID 小于该值的部署"
// @Param limit query int false "返回数量，默认 50，最大 100"
// @Success 200 {object} response.Any{data=[]compute.DeploymentView}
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
	if _, err := GetProject(ctx, id); err != nil {
		Respond(c, nil, err)
		return
	}
	deployments, err := ListDeployments(ctx, id, query.Before, query.Limit)
	Respond(c, deployments, err)
}

// GetDeploymentHandler returns one version and its current replicas.
// @Summary 查看边缘计算部署版本
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Success 200 {object} response.Any{data=compute.DeploymentView}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/deployments/{deployment_id} [get]
func GetDeploymentHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	deploymentID, ok := httpx.NamedIDParam(c, "deployment_id")
	if !ok {
		return
	}
	deployment, err := GetDeploymentView(db.WithPrimaryReads(c.Request.Context()), projectID, deploymentID)
	Respond(c, deployment, err)
}

// UploadDeploymentHandler ingests an immutable deployment package.
// @Summary 导入边缘计算部署
// @Tags openflare-compute
// @Accept multipart/form-data
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param source formData string false "部署来源，可选 upload、url 或 github_release，默认 upload"
// @Param file formData file false "upload 来源的 WASI HTTP 组件或部署包，最多 8 MiB"
// @Param url formData string false "url 来源的公网 HTTPS 下载地址"
// @Param repository formData string false "github_release 来源的 owner/repo"
// @Param tag formData string false "GitHub Release 标签，留空时选择最新发布"
// @Param asset formData string false "GitHub Release 中的精确资产名"
// @Success 200 {object} response.Any{data=compute.Deployment}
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
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, computepackage.MaxPackageBytes+multipartAllowance)
	if err := c.Request.ParseMultipartForm(multipartMemory); err != nil {
		response.AbortBadRequest(c, ErrInvalidPackage.Error())
		return
	}
	defer func() {
		if err := c.Request.MultipartForm.RemoveAll(); err != nil {
			logger.WarnF(c.Request.Context(), "remove temporary compute upload: %v", err)
		}
	}()
	userID, ok := OperatorUserID(c)
	if !ok {
		return
	}
	source, file, err := bindDeploymentSource(c.Request.MultipartForm)
	if err != nil {
		Respond(c, nil, err)
		return
	}
	if file != nil {
		defer func() { _ = file.Close() }()
	}
	deployment, err := ingestDeployment(c.Request.Context(), id, userID, source)
	Respond(c, deployment, err)
}

func bindDeploymentSource(form *multipart.Form) (deploymentSource, multipart.File, error) {
	keys := [...]string{"source", "url", "repository", "tag", "asset"}
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		if field := form.Value[key]; len(field) == 1 {
			values[key] = field[0]
		} else if len(field) > 1 {
			return deploymentSource{}, nil, ErrInvalidSource
		}
	}
	source := deploymentSource{
		Kind:       values["source"],
		URL:        strings.TrimSpace(values["url"]),
		Repository: strings.TrimSpace(values["repository"]),
		Tag:        values["tag"],
		Asset:      values["asset"],
	}
	switch source.Kind {
	case "", sourceUpload:
		return bindUploadedArtifact(form, source)
	case sourceURL:
		if len(form.File) == 0 && source.URL != "" && len(source.URL) <= maxSourceURLBytes &&
			source.Repository == "" && source.Tag == "" && source.Asset == "" {
			return source, nil, nil
		}
	case sourceGitHub:
		if len(form.File) == 0 && source.URL == "" && source.Repository != "" && source.Asset != "" {
			return source, nil, nil
		}
	}
	return deploymentSource{}, nil, ErrInvalidSource
}

func bindUploadedArtifact(form *multipart.Form, source deploymentSource) (deploymentSource, multipart.File, error) {
	files := form.File["file"]
	if len(files) != 1 || len(form.File) != 1 || source.URL != "" ||
		source.Repository != "" || source.Tag != "" || source.Asset != "" {
		return deploymentSource{}, nil, ErrInvalidSource
	}
	header := files[0]
	if len(header.Filename) > maxSourceLabelBytes {
		return deploymentSource{}, nil, ErrInvalidSource
	}
	file, err := header.Open()
	if err != nil {
		return deploymentSource{}, nil, err
	}
	source.Kind, source.File, source.Size, source.Filename = sourceUpload, file, header.Size, header.Filename
	return source, file, nil
}

// DeployHandler records the desired package in one execution region.
// @Summary 部署运行包到区域
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param body body deployTargetInput true "运行包、当前修订号、可选执行区与可选计算节点列表"
// @Success 200 {object} response.Any{data=compute.Project}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/deploy [post]
func DeployHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input deployTargetInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	userID, ok := OperatorUserID(c)
	if !ok {
		return
	}
	project, err := DeployTarget(c.Request.Context(), userID, id, DeployTargetInput{
		DeploymentID:    input.DeploymentID,
		RegionID:        input.RegionID,
		IntentRevision:  *input.IntentRevision,
		ExecutorNodeIDs: input.ExecutorNodeIDs,
	})
	Respond(c, project, err)
}

// RevokeHandler clears all regional targets and fences previous intent revisions.
// @Summary 撤销边缘计算项目的部署
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param body body revokeTarget true "当前发布意图修订号"
// @Success 200 {object} response.Any{data=compute.Project}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/revoke [post]
func RevokeHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var target revokeTarget
	if c.ShouldBindJSON(&target) != nil {
		response.AbortBadRequest(c, "invalidComputeReleaseTarget")
		return
	}
	userID, ok := OperatorUserID(c)
	if !ok {
		return
	}
	project, err := RevokeProject(c.Request.Context(), userID, id, *target.IntentRevision)
	Respond(c, project, err)
}

// RuntimeHandler changes the lifecycle state of all targets in a Compute project.
// @Summary 启动、停止或重启边缘计算应用
// @Tags openflare-compute
// @Accept json
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param body body runtimeInput true "生命周期操作与当前发布意图修订号"
// @Success 200 {object} response.Any{data=compute.Project}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/runtime [post]
func RuntimeHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input runtimeInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	userID, ok := OperatorUserID(c)
	if !ok {
		return
	}
	project, err := ChangeRuntime(c.Request.Context(), userID, id, RuntimeInput{
		IntentRevision: *input.IntentRevision,
		Action:         input.Action,
	})
	Respond(c, project, err)
}

func bindListQuery(c *gin.Context) (listQuery, bool) {
	query := listQuery{Limit: DefaultListLimit}
	if c.ShouldBindQuery(&query) != nil || query.Limit == 0 {
		response.AbortBadRequest(c, "invalidComputeListQuery")
		return query, false
	}
	return query, true
}

// Respond translates domain errors into stable HTTP response envelopes.
func Respond(c *gin.Context, data any, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, response.OK(data))
	case errors.Is(err, ErrInvalidName), errors.Is(err, ErrInvalidPackage), errors.Is(err, ErrInvalidSource), errors.Is(err, ErrInvalidTargetNodes):
		response.AbortBadRequest(c, err.Error())
	case errors.Is(err, ErrSourceAsset):
		response.AbortNotFound(c, ErrSourceAsset.Error())
	case errors.Is(err, ErrSourceFetch):
		logger.WarnF(c.Request.Context(), "import Compute deployment: %v", err)
		response.AbortBadRequest(c, ErrSourceFetch.Error())
	case errors.Is(err, ErrNotFound):
		response.AbortNotFound(c, "computeResourceNotFound")
	case errors.Is(err, ErrIntentChanged):
		response.AbortConflict(c, "computeIntentChanged")
	case errors.Is(err, ErrProjectInUse):
		response.AbortConflict(c, "computeProjectInUse")
	case errors.Is(err, ErrRuntimeState):
		response.AbortConflict(c, "computeRuntimeStateConflict")
	case errors.Is(err, upload.ErrIngestStorageReadOnly):
		response.AbortConflict(c, "computeStorageReadOnly")
	default:
		logger.ErrorF(c.Request.Context(), "compute operation %s: %v", c.FullPath(), err)
		response.AbortInternal(c, "computeOperationFailed")
	}
}
