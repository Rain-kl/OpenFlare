// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"net/http"
	"strings"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const (
	defaultCacheAnalyticsHours = 24
	maxCacheAnalyticsHours     = 168
	defaultCacheAnalyticsTopN  = 20
	maxCacheAnalyticsTopN      = 100
)

// CacheAnalyticsQuery defines filters for edge cache performance analytics.
type CacheAnalyticsQuery struct {
	NodeID string
	Host   string
	Hours  int
	Limit  int
}

// CacheAnalyticsResponse wraps the analytics report with its resolved query window.
type CacheAnalyticsResponse struct {
	Hours int                                 `json:"hours"`
	Since time.Time                           `json:"since"`
	Until time.Time                           `json:"until"`
	analyticsmodel.CacheAnalyticsReport
}

// GetCacheAnalytics computes edge cache effectiveness, uncached reasons, and repeated origin assets.
func GetCacheAnalytics(ctx context.Context, input CacheAnalyticsQuery) (*CacheAnalyticsResponse, error) {
	hours := input.Hours
	if hours <= 0 {
		hours = defaultCacheAnalyticsHours
	}
	if hours > maxCacheAnalyticsHours {
		hours = maxCacheAnalyticsHours
	}
	limit := input.Limit
	if limit <= 0 {
		limit = defaultCacheAnalyticsTopN
	}
	if limit > maxCacheAnalyticsTopN {
		limit = maxCacheAnalyticsTopN
	}
	until := time.Now().UTC()
	since := until.Add(-time.Duration(hours) * time.Hour)
	query := model.OpenFlareAccessLogQuery{
		NodeID:    strings.TrimSpace(input.NodeID),
		ExactHost: strings.ToLower(strings.TrimSpace(input.Host)),
		Since:     since,
		Until:     until,
	}
	report, err := cpobs.CacheAnalyticsAccessLogs(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	return &CacheAnalyticsResponse{
		Hours:                hours,
		Since:                since,
		Until:                until,
		CacheAnalyticsReport: report,
	}, nil
}

// GetCacheAnalyticsHandler 获取边缘缓存分析报告。
// @Summary 获取边缘缓存分析报告
// @Description 返回全站命中率、符合条件请求命中率、带宽命中率、本机/邻居命中占比、未缓存原因分布及重复回源资源排行，需要管理员权限
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param node_id query string false "节点 ID"
// @Param host query string false "请求 Host"
// @Param hours query int false "统计时间范围（小时，默认 24，最大 168）"
// @Param limit query int false "排行条目上限（默认 20，最大 100）"
// @Success 200 {object} response.Any{data=observability.CacheAnalyticsResponse} "边缘缓存分析报告"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/access-logs/cache-analytics [get]
func GetCacheAnalyticsHandler(c *gin.Context) {
	result, err := GetCacheAnalytics(c.Request.Context(), CacheAnalyticsQuery{
		NodeID: c.Query("node_id"),
		Host:   c.Query("host"),
		Hours:  readQueryInt(c, "hours"),
		Limit:  readQueryInt(c, "limit"),
	})
	if abortObservabilityError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}
