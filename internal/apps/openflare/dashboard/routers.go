// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package dashboard

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const errDashboardLoadFailed = "failed to load dashboard overview"

type overviewQuery struct {
	Hours int `form:"hours" binding:"oneof=24 72 168"`
}

// GetOverviewHandler 获取仪表盘概览数据。
// @Summary 获取仪表盘概览
// @Description 聚合节点与可观测性数据，返回 OpenFlare 控制台仪表盘概览，需要管理员权限
// @Tags openflare-dashboard
// @Produce json
// @Security SessionCookie
// @Param hours query int false "统计时间范围（24、72 或 168 小时，默认 24）"
// @Success 200 {object} response.Any{data=dashboard.OverviewPayload} "仪表盘概览"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/dashboard/overview [get]
func GetOverviewHandler(c *gin.Context) {
	query := overviewQuery{Hours: defaultDashboardHours}
	if err := c.ShouldBindQuery(&query); err != nil {
		response.AbortBadRequest(c, errInvalidDashboardFilters)
		return
	}
	overview, err := GetOverviewForHours(c.Request.Context(), query.Hours)
	if err != nil {
		logger.ErrorF(c.Request.Context(), "[Dashboard] load overview failed: %v", err)
		response.AbortInternal(c, errDashboardLoadFailed)
		return
	}
	c.JSON(http.StatusOK, response.OK(overview))
}
