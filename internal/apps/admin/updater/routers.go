// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package updater

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// GetUpdateStatus 获取应用更新状态
// @Summary 获取应用更新状态
// @Description 从系统配置指定的 GitHub 上游仓库查询最新兼容 Release，并与当前服务版本比较
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=updater.Status} "更新状态"
// @Failure 400 {object} response.Any "上游仓库配置无效或无可用版本"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "查询失败"
// @Router /api/v1/admin/update [get]
func GetUpdateStatus(c *gin.Context) {
	status, _, err := defaultManager.status(c.Request.Context())
	if err != nil {
		abortUpdaterError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(status))
}

// ApplyUpdate 下载并应用应用更新
// @Summary 下载并应用应用更新
// @Description 下载当前平台对应的 GitHub Actions Release 资产，替换当前二进制并重启进程
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any "升级已准备并即将重启"
// @Failure 400 {object} response.Any "当前版本不可升级"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 409 {object} response.Any "已有升级任务正在进行"
// @Failure 500 {object} response.Any "升级准备失败"
// @Router /api/v1/admin/update/apply [post]
func ApplyUpdate(c *gin.Context) {
	ctx := c.Request.Context()
	executable, stagedBinary, err := defaultManager.prepareUpgrade(ctx)
	if err != nil {
		abortUpdaterError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OKNil())
	defaultManager.scheduleRestart(ctx, executable, stagedBinary)
}
