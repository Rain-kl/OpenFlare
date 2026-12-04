// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const (
	defaultMetricsWindowHours = 24
	shortMetricsWindowHours   = 1
	shortMetricsBucketWindow  = 5 * time.Minute
)

type metricQuery struct {
	Hours        int    `form:"hours" binding:"omitempty,oneof=1 24 168"`
	DeploymentID uint   `form:"deployment_id"`
	NodeID       string `form:"node_id" binding:"omitempty,max=100"`
}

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
	var filter metricQuery
	if c.ShouldBindQuery(&filter) != nil {
		response.AbortBadRequest(c, "invalidComputeMetricsQuery")
		return
	}
	rows, err := queryMetrics(c.Request.Context(), projectID, filter)
	Respond(c, rows, err)
}

func queryMetrics(ctx context.Context, projectID uint, filter metricQuery) ([]analytics.ComputeMetricBucket, error) {
	ctx = db.WithPrimaryReads(ctx)
	if _, err := GetProject(ctx, projectID); err != nil {
		return nil, err
	}
	if filter.Hours == 0 {
		filter.Hours = defaultMetricsWindowHours
	}
	bucket := time.Hour
	if filter.Hours == shortMetricsWindowHours {
		bucket = shortMetricsBucketWindow
	}
	ls, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return ls.Observability.ComputeMetricBuckets(ctx, analytics.ComputeMetricQuery{
		ProjectID:     projectID,
		DeploymentID:  filter.DeploymentID,
		NodeID:        filter.NodeID,
		Since:         time.Now().UTC().Add(-time.Duration(filter.Hours) * time.Hour),
		BucketSeconds: int64(bucket / time.Second),
	})
}
