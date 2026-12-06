// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// ListFiles 获取系统上传的文件列表
// @Summary 获取文件列表
// @Description 分页获取系统上传的文件列表，支持文件名关键词、业务类型、扩展名、上传用户ID过滤
// @Tags admin
// @Produce json
// @Param page query int false "页码（默认 1）"
// @Param page_size query int false "每页数量（默认 20，最大 100）"
// @Param keyword query string false "文件名关键词（模糊匹配）"
// @Param type query string false "业务分类过滤"
// @Param extension query string false "扩展名过滤"
// @Param user_id query uint64 false "上传用户 ID"
// @Security SessionCookie
// @Success 200 {object} response.Any{data=listFilesResponse} "查询成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/uploads [get]
func ListFiles(c *gin.Context) {
	var req listFilesRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}

	res, err := listUploadFiles(c.Request.Context(), req)
	if err != nil {
		abortUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(res))
}

// DeleteFile 软删除文件记录
// @Summary 删除文件
// @Description 将文件状态置为 deleted（软删除），不会立即清理底层存储对象
// @Tags admin
// @Produce json
// @Param id path string true "文件 ID"
// @Security SessionCookie
// @Success 200 {object} response.Any "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 403 {object} response.Any "无权操作"
// @Failure 404 {object} response.Any "文件不存在"
// @Failure 409 {object} response.Any "系统保留类型或存储只读"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/uploads/{id} [delete]
func DeleteFile(c *gin.Context) {
	uploadID, ok := httpx.PositiveUint64Param(c, "id", errInvalidFileID)
	if !ok {
		return
	}

	if err := deleteUpload(c.Request.Context(), uploadID); err != nil {
		abortUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// GetDistinctUploadTypes 获取数据库中所有已存在的文件业务类型
// @Summary 获取文件业务类型列表
// @Description 返回数据库中所有已上传文件实际拥有的业务类型列表
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]string} "业务类型列表"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/uploads/types [get]
func GetDistinctUploadTypes(c *gin.Context) {
	types, err := listDistinctUploadTypes(c.Request.Context())
	if err != nil {
		abortUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(types))
}

// GetFileStats 获取系统上传的文件统计数据
// @Summary 获取文件统计数据
// @Description 返回系统级的总文件数、占用大小、最近 7 天新增趋势、文件类型/格式分布等数据
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=fileStatsResponse} "获取成功"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/uploads/stats [get]
func GetFileStats(c *gin.Context) {
	res, err := loadUploadStatsSummary(c.Request.Context())
	if err != nil {
		abortUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(res))
}

// ListMyFiles 获取当前用户上传的文件列表
// @Summary 获取我的文件列表
// @Description 分页获取当前登录用户上传的文件，支持文件名关键词、业务类型、扩展名过滤
// @Tags upload
// @Produce json
// @Param page query int false "页码（默认 1）"
// @Param page_size query int false "每页数量（默认 20，最大 100）"
// @Param keyword query string false "文件名关键词（模糊匹配）"
// @Param type query string false "业务分类过滤"
// @Param extension query string false "扩展名过滤"
// @Security SessionCookie
// @Success 200 {object} response.Any{data=listFilesResponse} "查询成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/upload/my [get]
func ListMyFiles(c *gin.Context) {
	currUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}

	var req listFilesRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}
	req.UserID = currUser.ID

	res, err := listUploadFiles(c.Request.Context(), req)
	if err != nil {
		abortUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(res))
}

// DeleteMyFile 软删除当前用户本人的文件
// @Summary 删除我的文件
// @Description 将当前用户本人的文件状态置为 deleted（软删除）
// @Tags upload
// @Produce json
// @Param id path string true "文件 ID"
// @Security SessionCookie
// @Success 200 {object} response.Any "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无权操作"
// @Failure 404 {object} response.Any "文件不存在"
// @Failure 409 {object} response.Any "系统保留类型或存储只读"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/upload/{id} [delete]
func DeleteMyFile(c *gin.Context) {
	currUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}

	uploadID, ok := httpx.PositiveUint64Param(c, "id", errInvalidFileID)
	if !ok {
		return
	}

	if err := deleteOwnedUpload(c.Request.Context(), currUser.ID, uploadID); err != nil {
		abortUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// UpdateMyFile 更新当前用户本人的文件信息
// @Summary 更新我的文件信息
// @Description 更新当前用户本人的文件名或访问权限模式 (AccessMode)
// @Tags upload
// @Accept json
// @Produce json
// @Param id path string true "文件 ID"
// @Param request body updateMyFileRequest true "更新字段"
// @Security SessionCookie
// @Success 200 {object} response.Any{data=model.Upload} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无权操作"
// @Failure 404 {object} response.Any "文件不存在"
// @Failure 409 {object} response.Any "存储只读"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/upload/{id} [put]
func UpdateMyFile(c *gin.Context) {
	currUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}

	uploadID, ok := httpx.PositiveUint64Param(c, "id", errInvalidFileID)
	if !ok {
		return
	}

	var req updateMyFileRequest
	if !httpx.BindJSON(c, &req) {
		return
	}

	upload, err := updateOwnedUpload(c.Request.Context(), currUser.ID, uploadID, req)
	if err != nil {
		abortUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(upload))
}
