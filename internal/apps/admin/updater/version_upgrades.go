// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package updater

import (
	"net/http"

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
// @Failure 403 {object} response.Any "无管理员权限"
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
