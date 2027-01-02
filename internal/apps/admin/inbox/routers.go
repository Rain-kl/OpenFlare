// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package inbox

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

func currentAdminID(c *gin.Context) (uint64, bool) {
	currUser, ok := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if !ok || currUser == nil || currUser.ID == 0 {
		response.AbortUnauthorized(c, errInboxUnauthorized)
		return 0, false
	}
	return currUser.ID, true
}

// GetSummary 获取当前管理员的站内信未读摘要
// @Summary 获取站内信未读摘要
// @Description 返回当前登录管理员的未读站内信数量与最新消息 ID，需要管理员权限
// @Tags admin-inbox
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=inbox.Summary} "未读摘要"
// @Failure 401 {object} response.Any "未登录"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/inbox/summary [get]
func GetSummary(c *gin.Context) {
	userID, ok := currentAdminID(c)
	if !ok {
		return
	}
	summary, err := getSummary(c.Request.Context(), userID)
	if err != nil {
		abortInboxError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(summary))
}

// ListMessages 分页查询当前管理员的站内信
// @Summary 分页查询站内信列表
// @Description 按未读状态、优先级和来源筛选当前管理员可见的站内信，返回最大消息 ID 作为批量已读上界
// @Tags admin-inbox
// @Produce json
// @Security SessionCookie
// @Param unread query bool false "仅查看未读"
// @Param priority query string false "优先级过滤 (P0-P3)"
// @Param source query string false "来源标识过滤"
// @Param page query int false "页码"
// @Param page_size query int false "每页数量"
// @Success 200 {object} response.Any{data=inbox.ListResult} "站内信列表"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/inbox/messages [get]
func ListMessages(c *gin.Context) {
	userID, ok := currentAdminID(c)
	if !ok {
		return
	}
	var query ListMessagesQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.AbortBadRequest(c, errInvalidInboxQuery)
		return
	}
	res, err := listMessages(c.Request.Context(), userID, query)
	if err != nil {
		abortInboxError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(res))
}

// GetMessage 获取单封站内信详情
// @Summary 获取站内信详情
// @Description 返回单封站内信正文与本人阅读状态，读取本身不会修改已读状态；无权查看时返回 404
// @Tags admin-inbox
// @Produce json
// @Security SessionCookie
// @Param id path int true "消息 ID"
// @Success 200 {object} response.Any{data=inbox.MessageItem} "站内信详情"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "消息不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/inbox/messages/{id} [get]
func GetMessage(c *gin.Context) {
	userID, ok := currentAdminID(c)
	if !ok {
		return
	}
	messageID, ok := httpx.PositiveUint64Param(c, "id", errInvalidMessageID)
	if !ok {
		return
	}
	item, err := getMessage(c.Request.Context(), userID, messageID)
	if err != nil {
		abortInboxError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// SetReadState 更新单封站内信的已读状态
// @Summary 更新站内信已读状态
// @Description 幂等更新当前管理员对指定站内信的已读或未读状态
// @Tags admin-inbox
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "消息 ID"
// @Param request body inbox.SetReadStateRequest true "目标状态"
// @Success 200 {object} response.Any{data=inbox.MessageItem} "更新后的站内信"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "消息不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/inbox/messages/{id}/read-state [put]
func SetReadState(c *gin.Context) {
	userID, ok := currentAdminID(c)
	if !ok {
		return
	}
	messageID, ok := httpx.PositiveUint64Param(c, "id", errInvalidMessageID)
	if !ok {
		return
	}
	var req SetReadStateRequest
	if !httpx.BindJSON(c, &req) {
		return
	}
	if req.Read == nil {
		response.AbortBadRequest(c, errInvalidInboxQuery)
		return
	}
	item, err := setReadState(c.Request.Context(), userID, messageID, *req.Read)
	if err != nil {
		abortInboxError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// MarkReadAll 批量将符合条件的站内信标为已读
// @Summary 批量标为已读
// @Description 按当前优先级、来源筛选和消息 ID 上界，将当前管理员名下的未读站内信标为已读
// @Tags admin-inbox
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body inbox.MarkReadAllRequest true "批量已读条件"
// @Success 200 {object} response.Any{data=inbox.MarkReadAllResponse} "更新数量"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/inbox/read-all [post]
func MarkReadAll(c *gin.Context) {
	userID, ok := currentAdminID(c)
	if !ok {
		return
	}
	var req MarkReadAllRequest
	if !httpx.BindJSON(c, &req) {
		return
	}
	resp, err := markReadAll(c.Request.Context(), userID, req)
	if err != nil {
		abortInboxError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}
