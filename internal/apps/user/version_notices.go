// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package user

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

// GetPendingVersionNotices 获取当前用户待确认的版本升级或协议弹窗通知
// @Summary 获取待确认版本通知
// @Description 返回当前登录用户（或管理员）尚未确认的已应用版本升级提示或协议同意弹窗列表
// @Tags user
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=upgrade.PendingNoticesResponse} "待确认通知"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "不允许使用 API Token"
// @Failure 500 {object} response.Any "查询失败"
// @Router /api/v1/user/version-notices/pending [get]
func GetPendingVersionNotices(c *gin.Context) {
	currUser, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if currUser == nil {
		response.AbortUnauthorized(c, errLoginRequired)
		return
	}

	if config.Config != nil && config.Config.DemoMode {
		c.JSON(http.StatusOK, response.OK(upgrade.PendingNoticesResponse{
			CurrentVersion: upgrade.DisplayVersion(buildinfo.Version),
			Notices:        []upgrade.NoticeItem{},
		}))
		return
	}

	ctx := c.Request.Context()
	resp, err := upgrade.ListPendingNotices(ctx, currUser.ID, currUser.IsAdmin)
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to load pending version notices for user %d: %v", currUser.ID, err)
		response.AbortInternal(c, errLoadVersionNoticesFailed)
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}

// ConfirmVersionNotices 确认版本升级或协议通知弹窗
// @Summary 确认版本通知
// @Description 记录当前用户对已应用版本升级弹窗或协议条款的确认状态
// @Tags user
// @Accept json
// @Produce json
// @Param request body upgrade.ConfirmNoticesRequest true "确认请求参数"
// @Security SessionCookie
// @Success 200 {object} response.Any "确认成功"
// @Failure 400 {object} response.Any "参数错误或未勾选同意条款"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无权限或不允许使用 API Token"
// @Failure 404 {object} response.Any "版本通知不存在"
// @Failure 500 {object} response.Any "确认失败"
// @Router /api/v1/user/version-notices/confirm [post]
func ConfirmVersionNotices(c *gin.Context) {
	currUser, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if currUser == nil {
		response.AbortUnauthorized(c, errLoginRequired)
		return
	}

	var req upgrade.ConfirmNoticesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errBindParamsFailed)
		return
	}

	ctx := c.Request.Context()
	err := upgrade.ConfirmNotices(ctx, currUser.ID, currUser.IsAdmin, req)
	if err != nil {
		switch {
		case errors.Is(err, upgrade.ErrInvalidNoticeSelection):
			response.AbortBadRequest(c, errInvalidVersionNotice)
		case errors.Is(err, upgrade.ErrConsentRequired):
			response.AbortBadRequest(c, errVersionConsentRequired)
		case errors.Is(err, upgrade.ErrNoticeNotFound):
			response.AbortNotFound(c, errVersionNoticeNotFound)
		case errors.Is(err, upgrade.ErrNoticeForbidden):
			response.AbortForbidden(c, errVersionNoticeForbidden)
		default:
			logger.ErrorF(ctx, "[User] Failed to confirm version notices for user %d: %v", currUser.ID, err)
			response.AbortInternal(c, errConfirmVersionNotice)
		}
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}
