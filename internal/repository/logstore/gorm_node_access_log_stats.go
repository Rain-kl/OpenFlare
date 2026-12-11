// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *gormLogStore) BucketAggregates(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogBucketAggregate, error) {
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	type row struct {
		BucketEpoch      int64
		RequestCount     int64
		SuccessCount     int64
		ClientErrorCount int64
		ServerErrorCount int64
		Status2xxCount   int64 `gorm:"column:status_2xx_count"`
		Status4xxCount   int64 `gorm:"column:status_4xx_count"`
		Status5xxCount   int64 `gorm:"column:status_5xx_count"`
		UniqueIPCount    int64
		UniqueHostCount  int64
		BytesSent        int64
		RequestLength    int64
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	// 对齐 CH BucketAggregatesNodeAccessLogs：success/client_error/server_error、
	// 排除空串的 distinct IP/Host、bytes_sent/request_length 求和。
	q = q.Select(
		expr + " AS bucket_epoch, " +
			"COUNT(*) AS request_count, " +
			"COUNT(*) FILTER (WHERE status_code < 400) AS success_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 400 AND status_code < 500) AS client_error_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 500) AS server_error_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 200 AND status_code < 300) AS status_2xx_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 400 AND status_code < 500) AS status_4xx_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 500) AS status_5xx_count, " +
			distinctNonEmptyCountSQL(s.db, "remote_addr") + " AS unique_ip_count, " +
			distinctNonEmptyCountSQL(s.db, "host") + " AS unique_host_count, " +
			"COALESCE(SUM(bytes_sent),0) AS bytes_sent, " +
			"COALESCE(SUM(request_length),0) AS request_length",
	)
	if err := q.Group(expr).Order("bucket_epoch ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.NodeAccessLogBucketAggregate, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.NodeAccessLogBucketAggregate{
			BucketEpoch:      r.BucketEpoch,
			RequestCount:     r.RequestCount,
			SuccessCount:     r.SuccessCount,
			ClientErrorCount: r.ClientErrorCount,
			ServerErrorCount: r.ServerErrorCount,
			Status2xxCount:   r.Status2xxCount,
			Status4xxCount:   r.Status4xxCount,
			Status5xxCount:   r.Status5xxCount,
			UniqueIPCount:    r.UniqueIPCount,
			UniqueHostCount:  r.UniqueHostCount,
			BytesSent:        r.BytesSent,
			RequestLength:    r.RequestLength,
		}
	}
	return out, nil
}

// CountBuckets 返回过滤窗口内的时间分桶数量。
func (s *gormLogStore) CountBuckets(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (int64, error) {
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	var total int64
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	if err := q.Group(expr).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// BucketDimensions 返回分桶 × 维度值计数（维度值为 trim 后文本）。
func (s *gormLogStore) BucketDimensions(ctx context.Context, query model.OpenFlareAccessLogQuery, column string, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogBucketDimension, error) {
	col, ok := nodeAccessLogValueColumn(column)
	if !ok {
		return nil, fmt.Errorf("unsupported bucket dimension column: %s", column)
	}
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	valueExpr := "trim(" + textCastSQL(s.db, col) + ")"
	type row struct {
		BucketEpoch int64
		Value       string
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Select(expr + " AS bucket_epoch, " + valueExpr + " AS value").
		Where(valueExpr + " != ''")
	if err := q.Group(expr + ", " + valueExpr).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.NodeAccessLogBucketDimension, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.NodeAccessLogBucketDimension{BucketEpoch: r.BucketEpoch, Value: r.Value}
	}
	return out, nil
}

// IPAggregates 按 remote_addr 聚合（exactRemoteAddr 时精确到指定 IP）。
func (s *gormLogStore) IPAggregates(ctx context.Context, query model.OpenFlareAccessLogQuery, exactRemoteAddr bool) ([]analyticsmodel.NodeAccessLogIPAggregate, error) {
	f := toNodeAccessLogFilter(query)
	type row struct {
		RemoteAddr       string
		RequestCount     int64
		SuccessCount     int64
		ClientErrorCount int64
		ServerErrorCount int64
		LastSeenEpoch    int64
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Select(`remote_addr, COUNT(*) AS request_count,
		COUNT(*) FILTER (WHERE status_code < 400) AS success_count,
		COUNT(*) FILTER (WHERE status_code >= 400 AND status_code < 500) AS client_error_count,
		COUNT(*) FILTER (WHERE status_code >= 500) AS server_error_count,
		MAX(` + epochSQL(s.db, "logged_at") + `) AS last_seen_epoch`)
	q = q.Where("remote_addr != ''")
	if exactRemoteAddr {
		trimmed := strings.TrimSpace(f.RemoteAddr)
		if trimmed == "" {
			return []analyticsmodel.NodeAccessLogIPAggregate{}, nil
		}
		q = q.Where("remote_addr = ?", trimmed)
	}
	if err := q.Group("remote_addr").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.NodeAccessLogIPAggregate, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.NodeAccessLogIPAggregate{
			RemoteAddr:       r.RemoteAddr,
			RequestCount:     r.RequestCount,
			SuccessCount:     r.SuccessCount,
			ClientErrorCount: r.ClientErrorCount,
			ServerErrorCount: r.ServerErrorCount,
			LastSeenEpoch:    r.LastSeenEpoch,
		}
	}
	return out, nil
}

// IPSummaries 按 IP 汇总（region 取过滤窗口内该 IP 最近一条日志的 region，对齐 CH
// argMax(region, logged_at)；recent_requests 恒 0）。
func (s *gormLogStore) IPSummaries(ctx context.Context, query model.OpenFlareAccessLogQuery, _ time.Time) ([]analyticsmodel.NodeAccessLogIPSummary, error) {
	f := toNodeAccessLogFilter(query)
	type row struct {
		RemoteAddr      string
		Region          string
		TotalRequests   int64
		Success2xxCount int64
		SuccessRatio    float64
		RequestLength   int64
		BytesSent       int64
		LastSeenEpoch   int64
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	// region 子查询携带与外层完全相同的过滤条件（复用 buildNodeAccessLogFilterParts），
	// 只取窗口内该 IP 最近一条：避免每个 IP 组全分区扫最新（可命中 (remote_addr, logged_at DESC)
	// 索引并分区裁剪）；cond 为空时省略 AND。
	cond, condArgs := buildNodeAccessLogFilterParts(s.db, f)
	regionExpr := `(SELECT t2.region FROM of_node_access_logs t2 WHERE t2.remote_addr = of_node_access_logs.remote_addr`
	if cond != "" {
		regionExpr += " AND " + cond
	}
	regionExpr += ` ORDER BY t2.logged_at DESC LIMIT 1)`
	selectStr := `
		remote_addr,
		` + regionExpr + ` AS region,
		COUNT(*) AS total_requests,
		COUNT(*) FILTER (WHERE status_code >= 200 AND status_code < 300) AS success2xx_count,
		CASE WHEN COUNT(*) = 0 THEN 0.0 ELSE CAST(COUNT(*) FILTER (WHERE status_code >= 200 AND status_code < 300) AS REAL) / CAST(COUNT(*) AS REAL) END AS success_ratio,
		COALESCE(SUM(request_length),0) AS request_length,
		COALESCE(SUM(bytes_sent),0) AS bytes_sent,
		MAX(` + epochSQL(s.db, "logged_at") + `) AS last_seen_epoch`
	if len(condArgs) > 0 {
		// GORM Select(query, args...) 在字符串含恰好 len(args) 个 "?" 时把 args 作为 SELECT 子句
		// 参数（绑定顺序在 WHERE 参数之前），与外层 applyNodeAccessLogFilter 的同一批参数不会错位。
		q = q.Select(selectStr, condArgs...)
	} else {
		q = q.Select(selectStr)
	}
	q = q.Where("remote_addr != ''")
	q = q.Group("remote_addr").Order("total_requests DESC, last_seen_epoch DESC, remote_addr ASC")
	// 对齐 CH IPSummariesNodeAccessLogs 的 0-based 分页（仅 PageSize>0 时分页）。
	q = applyNodeAccessLogPagination(q, f)
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.NodeAccessLogIPSummary, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.NodeAccessLogIPSummary{
			RemoteAddr:      r.RemoteAddr,
			Region:          r.Region,
			TotalRequests:   r.TotalRequests,
			Success2xxCount: r.Success2xxCount,
			SuccessRatio:    r.SuccessRatio,
			BytesReceived:   r.RequestLength,
			BytesSent:       r.BytesSent,
			RecentRequests:  0,
			LastSeenEpoch:   r.LastSeenEpoch,
		}
	}
	return out, nil
}

// CountIPSummaries 返回匹配过滤的 distinct IP 数量。
func (s *gormLogStore) CountIPSummaries(ctx context.Context, query model.OpenFlareAccessLogQuery) (int64, error) {
	f := toNodeAccessLogFilter(query)
	var total int64
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Where("remote_addr != ''")
	if err := q.Group("remote_addr").Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// WAFIPAggregates 按 IP 聚合 WAF 自动规则所需的状态码/主机分布。
func (s *gormLogStore) WAFIPAggregates(ctx context.Context, query model.OpenFlareAccessLogQuery) ([]analyticsmodel.NodeAccessLogWAFIPAggregate, error) {
	f := toNodeAccessLogFilter(query)
	type row struct {
		RemoteAddr       string
		RequestCount     int64
		Status404Count   int64
		ClientErrorCount int64
		ServerErrorCount int64
		LastSeenEpoch    int64
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Select(`remote_addr, COUNT(*) AS request_count,
		COUNT(*) FILTER (WHERE status_code = 404) AS status404_count,
		COUNT(*) FILTER (WHERE status_code >= 400 AND status_code < 500) AS client_error_count,
		COUNT(*) FILTER (WHERE status_code >= 500) AS server_error_count,
		MAX(` + epochSQL(s.db, "logged_at") + `) AS last_seen_epoch`)
	q = q.Where("remote_addr != ''")
	if err := q.Group("remote_addr").Scan(&rows).Error; err != nil {
		return nil, err
	}
	aggregates := make(map[string]*analyticsmodel.NodeAccessLogWAFIPAggregate)
	order := make([]string, 0, len(rows))
	for _, r := range rows {
		remoteAddr := strings.TrimSpace(r.RemoteAddr)
		if remoteAddr == "" {
			continue
		}
		aggregates[remoteAddr] = &analyticsmodel.NodeAccessLogWAFIPAggregate{
			RemoteAddr:       remoteAddr,
			RequestCount:     r.RequestCount,
			Status404Count:   r.Status404Count,
			ClientErrorCount: r.ClientErrorCount,
			ServerErrorCount: r.ServerErrorCount,
			IPHostCount:      0,
			LastSeenEpoch:    r.LastSeenEpoch,
			StatusCounts:     make(map[int]int64),
		}
		order = append(order, remoteAddr)
	}
	if len(aggregates) > 0 {
		if err := s.mergeWAFIPStatusAndHostCounts(ctx, f, aggregates); err != nil {
			return nil, err
		}
	}
	result := make([]analyticsmodel.NodeAccessLogWAFIPAggregate, 0, len(order))
	for _, remoteAddr := range order {
		if a := aggregates[remoteAddr]; a != nil {
			result = append(result, *a)
		}
	}
	return result, nil
}

// mergeWAFIPStatusAndHostCounts 一次扫描填充每 IP 状态码分布与 IP 字面量 host 计数
// （GROUP BY remote_addr, status_code, host；CH 对应 countIf(hostIsIP) 折入主查询 + 状态码二次聚合）。
// 不筛 host 非空以保持状态计数口径（含空 host 行）；isIPLiteralHost 对空 host 返回 false，
// 故空 host 不计入 IPHostCount，与旧 mergeWAFIPHostCounts 的 host 非空过滤语义一致。
func (s *gormLogStore) mergeWAFIPStatusAndHostCounts(ctx context.Context, f analyticsmodel.NodeAccessLogFilter, aggregates map[string]*analyticsmodel.NodeAccessLogWAFIPAggregate) error {
	type row struct {
		RemoteAddr string
		StatusCode int32
		Host       string
		RowCount   int64
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Select("remote_addr, status_code, host, COUNT(*) AS row_count").
		Where("remote_addr != ''")
	if err := q.Group("remote_addr, status_code, host").Scan(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		a := aggregates[strings.TrimSpace(r.RemoteAddr)]
		if a == nil {
			continue
		}
		if a.StatusCounts == nil {
			a.StatusCounts = make(map[int]int64)
		}
		a.StatusCounts[int(r.StatusCode)] += r.RowCount
		if isIPLiteralHost(r.Host) {
			a.IPHostCount += r.RowCount
		}
	}
	return nil
}

// IPTrend 按 IP × 时间桶聚合请求数。
func (s *gormLogStore) IPTrend(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogIPTrend, error) {
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	type row struct {
		BucketEpoch  int64
		RequestCount int64
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Select(expr + " AS bucket_epoch, COUNT(*) AS request_count")
	if err := q.Group(expr).Order("bucket_epoch ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.NodeAccessLogIPTrend, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.NodeAccessLogIPTrend{BucketEpoch: r.BucketEpoch, RequestCount: r.RequestCount}
	}
	return out, nil
}
