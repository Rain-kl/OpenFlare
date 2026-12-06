// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package push defines push notification HTTP routes.
package push

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// ListEvents 获取通知事件列表
// @Summary 获取所有通知事件
// @Description 返回系统配置的通知事件列表，包括预置和自定义事件，需要管理员权限
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]model.PushEvent} "通知事件列表"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/events [get]
func ListEvents(c *gin.Context) {
	events, err := listLocalizedPushEvents(c.Request.Context(), response.Locale(c))
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(events))
}

// ListBuiltInEvents 获取内置通知事件列表
// @Summary 获取所有内置通知事件
// @Description 返回系统定义的所有内置通知事件元数据，供前端下拉框选择，需要管理员权限
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]EventMetadata} "内置通知事件列表"
// @Router /api/v1/admin/push/events/builtin [get]
func ListBuiltInEvents(c *gin.Context) {
	c.JSON(http.StatusOK, response.OK(listLocalizedBuiltInEvents(response.Locale(c))))
}

// CreateEvent 创建通知事件
// @Summary 创建通知事件
// @Description 绑定系统内置事件或异步任务、推送渠道、接收目标并创建通知事件配置，需要管理员权限
// @Tags admin-push
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body push.CreateEventRequest true "创建参数"
// @Success 200 {object} response.Any{data=model.PushEvent} "创建成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/events [post]
func CreateEvent(c *gin.Context) {
	var req CreateEventRequest
	if !httpx.BindJSON(c, &req) {
		return
	}

	event, err := createPushEvent(c.Request.Context(), req)
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(localizePushEvent(response.Locale(c), event)))
}

// DeleteEvent 删除通知事件配置
// @Summary 删除通知事件配置
// @Description 删除数据库中的特定通知事件配置，需要管理员权限
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Param id path int true "事件 ID"
// @Success 200 {object} response.Any{data=string} "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "事件不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/events/{id} [delete]
func DeleteEvent(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", errInvalidEventID)
	if !ok {
		return
	}

	if err := deletePushEvent(c.Request.Context(), id); err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// UpdateEvent 更新通知事件
// @Summary 更新通知事件
// @Description 更新已有通知事件的推送渠道、接收目标和内容模板，需要管理员权限
// @Tags admin-push
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "事件 ID"
// @Param request body push.UpdateEventRequest true "更新参数"
// @Success 200 {object} response.Any{data=string} "修改成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "事件不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/events/{id} [put]
func UpdateEvent(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", errInvalidEventID)
	if !ok {
		return
	}

	var req UpdateEventRequest
	if !httpx.BindJSON(c, &req) {
		return
	}

	if err := updatePushEvent(c.Request.Context(), id, req); err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// ToggleEvent 快捷切换通知事件启用状态
// @Summary 快捷切换通知事件启用状态
// @Description 启用或禁用指定的通知事件
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Param id path int true "事件 ID"
// @Success 200 {object} response.Any{data=string} "切换成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "事件不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/events/{id}/toggle [post]
func ToggleEvent(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", errInvalidEventID)
	if !ok {
		return
	}

	enabled, err := togglePushEvent(c.Request.Context(), id)
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(enabled))
}

// ListHistories 分页获取通知推送历史
// @Summary 分页获取通知推送历史
// @Description 返回分页的通知历史日志数据，需要管理员权限
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Param page query int false "当前页码"
// @Param page_size query int false "分页大小"
// @Param event_key query string false "过滤事件名称"
// @Param status query string false "过滤发送状态"
// @Success 200 {object} response.Any{data=push.pushHistoriesResponse} "推送历史列表"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/histories [get]
func ListHistories(c *gin.Context) {
	resp, err := listPushHistories(
		c.Request.Context(),
		c.Query("event_key"),
		c.Query("status"),
		c.DefaultQuery("page", "1"),
		c.DefaultQuery("page_size", "20"),
	)
	if err != nil {
		abortPushError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OK(resp))
}

// TestPush 测试推送通道发送
// @Summary 测试推送通道发送
// @Description 接收临时通知渠道配置并在本地同步调用 Pusher.Send 发送测试消息
// @Tags admin-push
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body push.TestPushRequest true "测试请求体"
// @Success 200 {object} response.Any{data=string} "测试成功"
// @Failure 400 {object} response.Any "参数或通道发送错误"
// @Router /api/v1/admin/push/test [post]
func TestPush(c *gin.Context) {
	var req TestPushRequest
	if !httpx.BindJSON(c, &req) {
		return
	}

	if err := testPush(c.Request.Context(), req); err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}
