// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package updater

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"
	"github.com/Rain-kl/OpenFlare/internal/platform/upgrade"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

// ListVersionUpgrades 获取平台版本升级历史与确认状态
// @Summary 获取平台版本升级历史
// @Description 返回平台版本表中记录的版本升级应用状态、错误信息与弹窗确认记录，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=upgrade.VersionUpgradesResponse} "版本升级历史"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "查询失败"
// @Router /api/v1/admin/update/history [get]
func ListVersionUpgrades(c *gin.Context) {
	ctx := c.Request.Context()
	resp, err := upgrade.ListVersionUpgrades(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[Updater] Failed to list version upgrades: %v", err)
		response.AbortInternal(c, errVersionHistoryLoad)
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// GetPendingUpgradeNotices 获取待管理员确认的版本升级提示列表
// @Summary 获取待确认版本升级提示
// @Description 返回已完成应用但尚未被管理员确认的版本升级记录列表，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=upgrade.PendingNoticesResponse} "待确认升级提示"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "查询失败"
// @Router /api/v1/admin/update/pending-notice [get]
func GetPendingUpgradeNotices(c *gin.Context) {
	if config.Config != nil && config.Config.DemoMode {
		c.JSON(http.StatusOK, response.OK(upgrade.PendingNoticesResponse{
			CurrentVersion: upgrade.DisplayVersion(buildinfo.Version),
			Notices:        []upgrade.NoticeItem{},
		}))
		return
	}

	ctx := c.Request.Context()
	resp, err := upgrade.ListPendingUpgradeNotices(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[Updater] Failed to load pending upgrade notices: %v", err)
		response.AbortInternal(c, errPendingUpgradeLoad)
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// ConfirmUpgradeNotices 确认版本升级成功弹窗
// @Summary 确认版本升级弹窗
// @Description 将指定已应用版本标记为管理员已确认，不再重复弹出升级提示
// @Tags admin
// @Accept json
// @Produce json
// @Param request body upgrade.ConfirmNoticesRequest true "确认版本列表"
// @Security SessionCookie
// @Success 200 {object} response.Any "确认成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "不允许使用 API Token"
// @Failure 404 {object} response.Any "无管理员权限或版本不存在"
// @Failure 500 {object} response.Any "确认失败"
// @Router /api/v1/admin/update/confirm-notice [post]
func ConfirmUpgradeNotices(c *gin.Context) {
	currUser, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if currUser == nil {
		response.AbortUnauthorized(c, errUpgradePrepareFailed)
		return
	}

	var req upgrade.ConfirmNoticesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errInvalidUpgradeSelection)
		return
	}

	ctx := c.Request.Context()
	err := upgrade.ConfirmUpgradeNotices(ctx, currUser.ID, req.Versions)
	if err != nil {
		switch {
		case errors.Is(err, upgrade.ErrInvalidVersionSelection):
			response.AbortBadRequest(c, errInvalidUpgradeSelection)
		case errors.Is(err, upgrade.ErrUpgradeNoticeNotFound):
			response.AbortNotFound(c, errUpgradeNoticeNotFound)
		default:
			logger.ErrorF(ctx, "[Updater] Failed to confirm upgrade notices for admin %d: %v", currUser.ID, err)
			response.AbortInternal(c, errConfirmUpgradeNotice)
		}
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}
