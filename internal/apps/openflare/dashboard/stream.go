// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package dashboard

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	pressureBucketMinutes24h   = 3
	pressureBucketMinutes72h   = 10
	pressureBucketMinutes168h  = 15
	dashboardStreamLifetime    = 5 * time.Minute
	dashboardStreamHeartbeat   = 15 * time.Second
	dashboardQueryTimeout      = 15 * time.Second
	errInvalidDashboardFilters = "invalidDashboardFilters"
)

type streamQuery struct {
	Hours int      `form:"hours" binding:"oneof=24 72 168"`
	Hosts []string `form:"hosts"`
}

func pressureBucketMinutesForHours(hours int) int {
	switch hours {
	case dashboardHours3Days:
		return pressureBucketMinutes72h
	case dashboardHours7Days:
		return pressureBucketMinutes168h
	default:
		return pressureBucketMinutes24h
	}
}

type streamOverview struct {
	Traffic          Traffic              `json:"traffic"`
	Distributions    distributionsPayload `json:"distributions"`
	CountryLatencies [][]any              `json:"country_latencies"`
	Traffic24h       [][]any              `json:"traffic_24h"`
	Capacity24h      [][]any              `json:"capacity_24h"`
	Network24h       [][]any              `json:"network_24h"`
	Nodes            [][]any              `json:"nodes"`
}

type streamPressure struct {
	GeneratedAt   time.Time  `json:"generated_at"`
	BucketStart   int64      `json:"bucket_start"`
	BucketSeconds int        `json:"bucket_seconds"`
	Buckets       [][2]int64 `json:"buckets"`
	TopHosts      [][]any    `json:"top_hosts"`
	TopIPs        [][]any    `json:"top_ips"`
}

// StreamOverviewHandler streams snapshots for the dashboard home page.
// @Summary 订阅数据看板首页
// @Description 通过 SSE 分别发送 overview 和 pressure 事件，每分钟更新。hours 控制整体看板统计窗口（24、72 或 168 小时，并自适应请求压力分桶粒度），hosts 仅筛选 pressure。section-error 的数据为出错的事件名称。
// @Tags openflare-dashboard
// @Produce text/event-stream
// @Security SessionCookie
// @Param hours query int false "统计时间范围（24、72 或 168 小时，默认 24）"
// @Param hosts query []string false "请求压力域名筛选（重复传递 hosts）" collectionFormat(multi)
// @Success 200 {string} string "SSE 数据看板事件流"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限"
// @Router /api/v1/d/dashboard/overview/events [get]
func StreamOverviewHandler(c *gin.Context) {
	query := streamQuery{Hours: 24}
	if err := c.ShouldBindQuery(&query); err != nil {
		response.AbortBadRequest(c, errInvalidDashboardFilters)
		return
	}

	// Reconnection runs the session and administrator checks again.
	ctx, cancel := context.WithTimeout(c.Request.Context(), dashboardStreamLifetime)
	defer cancel()
	send, closeStream := httpx.EventStream(c)
	defer closeStream()
	refresh := time.NewTicker(time.Minute)
	defer refresh.Stop()
	heartbeat := time.NewTicker(dashboardStreamHeartbeat)
	defer heartbeat.Stop()

	if !send("heartbeat", "") || !sendDashboardUpdate(ctx, query, send) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if !send("heartbeat", "") {
				return
			}
		case <-refresh.C:
			if !sendDashboardUpdate(ctx, query, send) {
				return
			}
		}
	}
}

func sendDashboardUpdate(ctx context.Context, query streamQuery, send func(string, any) bool) bool {
	readCtx, cancel := context.WithTimeout(ctx, dashboardQueryTimeout)
	defer cancel()
	type result struct {
		event string
		value any
		err   error
	}
	const sectionCount = 2
	results := make(chan result, sectionCount)
	go func() {
		overview, err := GetOverviewForHours(readCtx, query.Hours)
		if err != nil {
			results <- result{event: "overview", err: err}
			return
		}
		results <- result{event: "overview", value: streamOverview{
			Traffic:          overview.Traffic,
			Distributions:    overview.Distributions,
			CountryLatencies: overview.CountryLatencies,
			Traffic24h:       overview.Trends.Traffic24h,
			Capacity24h:      overview.Trends.Capacity24h,
			Network24h:       overview.Trends.Network24h,
			Nodes:            overview.Nodes,
		}}
	}()
	go func() {
		bucketMinutes := pressureBucketMinutesForHours(query.Hours)
		pressure, err := observability.GetRequestPressure(readCtx, query.Hours, bucketMinutes, query.Hosts)
		if err != nil {
			results <- result{event: "pressure", err: err}
			return
		}
		results <- result{event: "pressure", value: streamPressure{
			GeneratedAt:   pressure.GeneratedAt,
			BucketStart:   pressure.BucketStart.Unix(),
			BucketSeconds: bucketMinutes * 60,
			Buckets:       pressure.Buckets,
			TopHosts:      compressDistributionItems(pressure.TopHosts),
			TopIPs:        compressDistributionItems(pressure.TopIPs),
		}}
	}()
	for range sectionCount {
		select {
		case <-ctx.Done():
			return false
		case frame := <-results:
			if frame.err != nil {
				if ctx.Err() != nil {
					return false
				}
				logger.ErrorF(ctx, "[Dashboard] load %s for event stream: %v", frame.event, frame.err)
				if !send("section-error", frame.event) {
					return false
				}
			} else if !send(frame.event, frame.value) {
				return false
			}
		}
	}
	return true
}
