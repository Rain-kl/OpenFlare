// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// ListChannelDefinitions 获取各种消息通道的表单配置定义列表
// @Summary 获取所有消息通道配置字段定义
// @Description 返回系统支持的所有消息通道类型（如飞书、邮件、自定义、Telegram）的动态表单定义，需要管理员权限
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]Definition} "通道配置定义列表"
// @Router /api/v1/admin/push/channels/definitions [get]
func ListChannelDefinitions(c *gin.Context) {
	c.JSON(http.StatusOK, response.OK(ListDefinitions()))
}

// ListChannels 获取消息通道列表
// @Summary 获取所有消息通道
// @Description 返回系统配置的所有消息通道列表，需要管理员权限
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]model.PushChannel} "消息通道列表"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/channels [get]
func ListChannels(c *gin.Context) {
	channels, err := listPushChannels(c.Request.Context())
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(channels))
}

// CreateChannel 创建消息通道
// @Summary 创建消息通道
// @Description 新建一个消息通道配置，需要管理员权限
// @Tags admin-push
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body push.CreateChannelRequest true "创建参数"
// @Success 200 {object} response.Any{data=model.PushChannel} "创建成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/channels [post]
func CreateChannel(c *gin.Context) {
	var req CreateChannelRequest
	if !httpx.BindJSON(c, &req) {
		return
	}

	channel, err := createPushChannel(c.Request.Context(), req)
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(channel))
}

// UpdateChannel 更新消息通道
// @Summary 更新消息通道
// @Description 修改消息通道配置，需要管理员权限
// @Tags admin-push
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path uint64 true "通道ID"
// @Param request body push.UpdateChannelRequest true "更新参数"
// @Success 200 {object} response.Any{data=model.PushChannel} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "通道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/channels/{id} [put]
func UpdateChannel(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", errInvalidChannelID)
	if !ok {
		return
	}

	var req UpdateChannelRequest
	if !httpx.BindJSON(c, &req) {
		return
	}

	channel, err := updatePushChannel(c.Request.Context(), id, req)
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(channel))
}

// DeleteChannel 删除消息通道
// @Summary 删除消息通道
// @Description 根据ID删除消息通道，需要管理员权限
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Param id path uint64 true "通道ID"
// @Success 200 {object} response.Any "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "通道不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/channels/{id} [delete]
func DeleteChannel(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", errInvalidChannelID)
	if !ok {
		return
	}

	if err := deletePushChannel(c.Request.Context(), id); err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// TestChannel 测试通道连通性
// @Summary 测试通道连通性
// @Description 触发一次临时的或现有的通道连通性推送测试，需要管理员权限
// @Tags admin-push
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body push.TestChannelRequest true "测试参数"
// @Success 200 {object} response.Any "测试触发成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/channels/test [post]
func TestChannel(c *gin.Context) {
	var req TestChannelRequest
	if !httpx.BindJSON(c, &req) {
		return
	}

	if err := testPushChannel(c.Request.Context(), req); err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}
