// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	_ "github.com/Rain-kl/OpenFlare/internal/model/analytics" // Swagger response schema.
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// MetricsHandler returns executor execution counters grouped by time.
// @Summary 查询计算应用的执行指标
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Param hours query int false "查询小时数，支持 1、24、168，默认 24"
// @Param deployment_id query int false "部署版本 ID"
// @Param node_id query string false "执行节点标识"
// @Success 200 {object} response.Any{data=[]analytics.ComputeMetricBucket}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id}/metrics [get]
func MetricsHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var filter cpcompute.MetricQuery
	if c.ShouldBindQuery(&filter) != nil {
		response.AbortBadRequest(c, "invalidComputeMetricsQuery")
		return
	}
	rows, err := cpcompute.QueryMetrics(c.Request.Context(), projectID, filter)
	Respond(c, rows, err)
}
