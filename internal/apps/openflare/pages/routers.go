// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package pages exposes HTTP handlers for OpenFlare static Pages deployments.
package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	cppages "github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

// View aliases cppages.View for Swagger documentation resolution.
type View = cppages.View

// Input aliases cppages.Input for Swagger documentation resolution.
type Input = cppages.Input

// SourceView aliases cppages.SourceView for Swagger documentation resolution.
type SourceView = cppages.SourceView

// SourceUpdateInput aliases cppages.SourceUpdateInput for Swagger documentation resolution.
type SourceUpdateInput = cppages.SourceUpdateInput

// SourceUpdateResult aliases cppages.SourceUpdateResult for Swagger documentation resolution.
type SourceUpdateResult = cppages.SourceUpdateResult

// SourceActionReceipt aliases cppages.SourceActionReceipt for Swagger documentation resolution.
type SourceActionReceipt = cppages.SourceActionReceipt

// DeploymentView aliases cppages.DeploymentView for Swagger documentation resolution.
type DeploymentView = cppages.DeploymentView

// UploadFromURLInput aliases cppages.UploadFromURLInput for Swagger documentation resolution.
type UploadFromURLInput = cppages.UploadFromURLInput

// DeploymentFileView aliases cppages.DeploymentFileView for Swagger documentation resolution.
type DeploymentFileView = cppages.DeploymentFileView

func handleLogicError(c *gin.Context, err error) bool {
	return abortPagesError(c, err, cppages.ErrPagesProjectNotFound, cppages.ErrPagesOperationFailed)
}

func handleSourceLogicError(c *gin.Context, err error) bool {
	return abortPagesError(c, err, cppages.ErrPagesSourceNotFound, cppages.ErrPagesSourceInternal)
}

func abortPagesError(c *gin.Context, err error, notFoundMsg, internalMsg string) bool {
	if err == nil {
		return false
	}
	if status, msg, matched := cppages.ClassifyError(err); matched {
		switch status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, msg)
		case http.StatusNotFound:
			if msg == "" {
				msg = notFoundMsg
			}
			response.AbortNotFound(c, msg)
		case http.StatusConflict:
			response.AbortConflict(c, msg)
		default:
			response.AbortInternal(c, internalMsg)
		}
		return true
	}
	logger.ErrorF(c.Request.Context(), "[Pages] API operation failed: error=%v", err)
	response.AbortInternal(c, internalMsg)
	return true
}

func decodeStrictJSON(c *gin.Context, target any, allowEmpty bool) bool {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		if allowEmpty && errors.Is(err, io.EOF) {
			return true
		}
		response.AbortBadRequest(c, cppages.ErrPagesSourceActionInvalid)
		return false
	}
	if err := cppages.EnsureJSONEOF(decoder); err != nil {
		response.AbortBadRequest(c, cppages.ErrPagesSourceActionInvalid)
		return false
	}
	return true
}

func deploymentIDParam(c *gin.Context) (uint, bool) {
	return httpx.NamedIDParam(c, "deployment_id")
}

func currentPagesActor(c *gin.Context) (string, bool) {
	userID, ok := oauth.CurrentUserID(c)
	if !ok {
		response.AbortUnauthorized(c, cppages.ErrPagesActorMissing)
		return "", false
	}
	return fmt.Sprintf("user:%d", userID), true
}

// ListProjectsHandler 列出全部 Pages 项目。
// @Summary 列出 Pages 项目
// @Description 返回全部 OpenFlare Pages 项目，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]pages.View} "Pages 项目列表"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages [get]
func ListProjectsHandler(c *gin.Context) {
	projects, err := cppages.ListProjects(c.Request.Context())
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(projects))
}

// GetProjectHandler 获取 Pages 项目详情。
// @Summary 获取 Pages 项目详情
// @Description 按 ID 返回 Pages 项目详情，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any{data=pages.View} "Pages 项目详情"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id} [get]
func GetProjectHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	project, err := cppages.GetProject(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(project))
}

// CreateProjectHandler 创建 Pages 项目。
// @Summary 创建 Pages 项目
// @Description 创建新的 OpenFlare Pages 项目，需要管理员权限
// @Tags openflare-pages
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body pages.Input true "项目参数"
// @Success 200 {object} response.Any{data=pages.View} "创建成功的项目"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages [post]
func CreateProjectHandler(c *gin.Context) {
	var input Input
	if !httpx.BindJSON(c, &input) {
		return
	}
	if userID, ok := oauth.CurrentUserID(c); ok {
		input.OwnerUserID = userID
	}
	project, err := cppages.CreateProject(c.Request.Context(), input)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(project))
}

// UpdateProjectHandler 更新 Pages 项目。
// @Summary 更新 Pages 项目
// @Description 按 ID 更新 OpenFlare Pages 项目，需要管理员权限
// @Tags openflare-pages
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Param request body pages.Input true "项目参数"
// @Success 200 {object} response.Any{data=pages.View} "更新后的项目"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/update [post]
func UpdateProjectHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input Input
	if !httpx.BindJSON(c, &input) {
		return
	}
	project, err := cppages.UpdateProject(c.Request.Context(), id, input)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(project))
}

// DeleteProjectHandler 删除 Pages 项目。
// @Summary 删除 Pages 项目
// @Description 按 ID 删除 OpenFlare Pages 项目，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/delete [post]
func DeleteProjectHandler(countSiteRefs func(context.Context, uint) (int64, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := httpx.IDParam(c)
		if !ok {
			return
		}
		if err := cppages.DeleteProject(c.Request.Context(), id, countSiteRefs); handleLogicError(c, err) {
			return
		}
		c.JSON(http.StatusOK, response.OKNil())
	}
}

// GetSourceHandler 获取 Pages 项目的部署源。
// @Summary 获取 Pages 部署源
// @Description 返回项目部署源配置与运行状态，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any{data=pages.SourceView} "部署源"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "项目或部署源不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/source [get]
func GetSourceHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	source, err := cppages.GetSource(c.Request.Context(), projectID)
	if handleSourceLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(source))
}

// UpdateSourceHandler 创建或更新 Pages 项目部署源。
// @Summary 更新 Pages 部署源
// @Description 支持 Remote URL 与公开 GitHub Release 来源；敏感地址仅写入，不会在响应中返回
// @Tags openflare-pages
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Param request body pages.SourceUpdateInput true "部署源配置"
// @Success 200 {object} response.Any{data=pages.SourceUpdateResult} "更新结果"
// @Failure 400 {object} response.Any "配置无效"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/source/update [post]
func UpdateSourceHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input SourceUpdateInput
	if !decodeStrictJSON(c, &input, false) {
		return
	}
	actor, ok := currentPagesActor(c)
	if !ok {
		return
	}
	result, err := cppages.UpdateSourceAs(c.Request.Context(), projectID, input, actor)
	if handleSourceLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}

// DeleteSourceHandler 将 Pages 项目切换回手动部署模式。
// @Summary 删除 Pages 部署源
// @Description 幂等删除持久部署源；已有部署历史与当前生产部署保持不变
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any{data=pages.SourceView} "手动来源视图"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/source/delete [post]
func DeleteSourceHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	source, err := cppages.DeleteSource(c.Request.Context(), projectID)
	if handleSourceLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(source))
}

// CheckSourceHandler 请求检查 Pages 部署源。
// @Summary 检查 Pages 部署源
// @Description 异步检查 GitHub Release 来源；Remote URL 来源不支持检查更新
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any{data=pages.SourceActionReceipt} "任务回执"
// @Failure 400 {object} response.Any "当前来源不支持检查"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "部署源不存在"
// @Failure 409 {object} response.Any "来源任务正在执行"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/source/check [post]
func CheckSourceHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	actor, ok := currentPagesActor(c)
	if !ok {
		return
	}
	receipt, err := cppages.DispatchSourceAction(c.Request.Context(), projectID, cppages.SourceActionCheck, actor, "")
	if handleSourceLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(receipt))
}

// SourceSyncInput is the optional source sync action payload.
type SourceSyncInput struct {
	ConfirmedRevision string `json:"confirmed_revision"`
}

// SyncSourceHandler 请求同步并发布 Pages 部署源。
// @Summary 同步并发布 Pages 部署源
// @Description 异步下载、校验并原子激活来源部署包；空请求体与空 JSON 对象均有效
// @Tags openflare-pages
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Param request body pages.SourceSyncInput false "同步参数"
// @Success 200 {object} response.Any{data=pages.SourceActionReceipt} "任务回执"
// @Failure 400 {object} response.Any "参数或来源类型无效"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "部署源不存在"
// @Failure 409 {object} response.Any "来源任务正在执行"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/source/sync [post]
func SyncSourceHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input SourceSyncInput
	if !decodeStrictJSON(c, &input, true) {
		return
	}
	actor, ok := currentPagesActor(c)
	if !ok {
		return
	}
	receipt, err := cppages.DispatchSourceAction(
		c.Request.Context(),
		projectID,
		cppages.SourceActionSync,
		actor,
		input.ConfirmedRevision,
	)
	if handleSourceLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(receipt))
}

// ListDeploymentsHandler 列出项目的全部部署。
// @Summary 列出 Pages 部署
// @Description 返回指定项目的全部部署记录，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any{data=[]pages.DeploymentView} "部署列表"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/deployments [get]
func ListDeploymentsHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	deployments, err := cppages.ListProjectDeployments(c.Request.Context(), id)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(deployments))
}

// UploadDeploymentHandler 上传 Pages 部署包。
// @Summary 上传 Pages 部署包
// @Description 为指定项目上传静态资源压缩包（zip/tar.gz/tar.xz/tar.bz2/tar/7z），需要管理员权限
// @Tags openflare-pages
// @Accept multipart/form-data
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Param package formData file true "部署包文件"
// @Success 200 {object} response.Any{data=pages.DeploymentView} "部署记录"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/deployments/upload [post]
func UploadDeploymentHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	file, err := c.FormFile("package")
	if err != nil {
		response.AbortBadRequest(c, cppages.ErrPagesPackageMissing)
		return
	}
	actor, ok := currentPagesActor(c)
	if !ok {
		return
	}
	deployment, err := cppages.UploadDeployment(c.Request.Context(), id, file, actor)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(deployment))
}

// UploadDeploymentFromURLHandler 从 URL 下载并创建 Pages 部署。
// @Summary 从 URL 导入 Pages 部署包
// @Description 已弃用的一次性 URL 导入；使用 trusted_internal 策略兼容内网与自签名证书，不创建持久部署源
// @Deprecated
// @Tags openflare-pages
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Param request body pages.UploadFromURLInput true "下载链接"
// @Success 200 {object} response.Any{data=pages.DeploymentView} "部署记录"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/deployments/upload-from-url [post]
func UploadDeploymentFromURLHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var req UploadFromURLInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, cppages.ErrPagesPackageURLRequired)
		return
	}
	actor, ok := currentPagesActor(c)
	if !ok {
		return
	}
	deployment, err := cppages.UploadDeploymentFromURL(c.Request.Context(), id, req.URL, actor)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(deployment))
}

// ActivateDeploymentHandler 激活 Pages 部署。
// @Summary 激活 Pages 部署
// @Description 将指定部署设为项目当前生效版本，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Success 200 {object} response.Any{data=pages.View} "激活后的项目"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目或部署不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/deployments/{deployment_id}/activate [post]
func ActivateDeploymentHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	deploymentID, ok := deploymentIDParam(c)
	if !ok {
		return
	}
	actor, ok := currentPagesActor(c)
	if !ok {
		return
	}
	project, err := cppages.ActivateDeploymentAs(c.Request.Context(), projectID, deploymentID, actor)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(project))
}

// DeleteDeploymentHandler 删除 Pages 部署。
// @Summary 删除 Pages 部署
// @Description 删除指定项目的部署记录，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param id path int true "项目 ID"
// @Param deployment_id path int true "部署 ID"
// @Success 200 {object} response.Any "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "项目或部署不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/{id}/deployments/{deployment_id}/delete [post]
func DeleteDeploymentHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	deploymentID, ok := deploymentIDParam(c)
	if !ok {
		return
	}
	if err := cppages.DeleteDeployment(c.Request.Context(), projectID, deploymentID); handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// ListDeploymentFilesHandler 列出部署文件清单。
// @Summary 列出 Pages 部署文件
// @Description 返回指定部署包含的文件清单，需要管理员权限
// @Tags openflare-pages
// @Produce json
// @Security SessionCookie
// @Param deployment_id path int true "部署 ID"
// @Success 200 {object} response.Any{data=[]pages.DeploymentFileView} "部署文件列表"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 404 {object} response.Any "部署不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/pages/deployments/{deployment_id}/files [get]
func ListDeploymentFilesHandler(c *gin.Context) {
	deploymentID, ok := deploymentIDParam(c)
	if !ok {
		return
	}
	files, err := cppages.ListDeploymentFiles(c.Request.Context(), deploymentID)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(files))
}
