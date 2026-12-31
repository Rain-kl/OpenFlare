// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

const (
	accessLogSortOrderAsc     = "asc"
	accessLogSortOrderDesc    = "desc"
	secondsPerMinute          = 60
	defaultBucketFoldMinutes  = 3
	defaultBucketSeconds      = defaultBucketFoldMinutes * secondsPerMinute
	defaultTrendBucketSeconds = 30 * secondsPerMinute
)

// ListAccessLogWAFIPAggregates returns per-IP aggregates for WAF automatic rules.
func ListAccessLogWAFIPAggregates(ctx context.Context, query model.OpenFlareAccessLogQuery) ([]*model.OpenFlareAccessLogWAFIPAggregate, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.AccessLogs.WAFIPAggregates(ctx, query)
	if err != nil {
		return nil, err
	}
	result := make([]*model.OpenFlareAccessLogWAFIPAggregate, 0, len(rows))
	for _, row := range rows {
		remoteAddr := strings.TrimSpace(row.RemoteAddr)
		if remoteAddr == "" {
			continue
		}
		statusCounts := make(map[int]int, len(row.StatusCounts))
		for code, count := range row.StatusCounts {
			statusCounts[code] = int(count)
		}
		result = append(result, &model.OpenFlareAccessLogWAFIPAggregate{
			RemoteAddr:       remoteAddr,
			RequestCount:     int(row.RequestCount),
			Status404Count:   int(row.Status404Count),
			ClientErrorCount: int(row.ClientErrorCount),
			ServerErrorCount: int(row.ServerErrorCount),
			IPHostCount:      int(row.IPHostCount),
			LastSeenEpoch:    row.LastSeenEpoch,
			StatusCounts:     statusCounts,
		})
	}
	return result, nil
}

// ListAccessLogs lists access logs matching query.
func ListAccessLogs(ctx context.Context, query model.OpenFlareAccessLogQuery) ([]*model.OpenFlareAccessLog, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.AccessLogs.List(ctx, query)
}

// CountAccessLogs counts access logs, distinct IPs, and total bytes sent matching query.
func CountAccessLogs(ctx context.Context, query model.OpenFlareAccessLogQuery) (int64, int64, int64, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	return s.AccessLogs.Count(ctx, query)
}

// TrafficSummaryAccessLogs returns window-level request, error, unique visitor, and byte totals.
func TrafficSummaryAccessLogs(ctx context.Context, query model.OpenFlareAccessLogQuery) (analyticsmodel.OpenFlareAccessLogTrafficSummary, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return analyticsmodel.OpenFlareAccessLogTrafficSummary{}, err
	}
	return s.AccessLogs.TrafficSummary(ctx, query)
}

// CacheAnalyticsAccessLogs returns hit rates, local/mesh share, uncached reasons, and repeated origin assets.
func CacheAnalyticsAccessLogs(ctx context.Context, query model.OpenFlareAccessLogQuery, limit int) (analyticsmodel.CacheAnalyticsReport, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, err
	}
	return s.AccessLogs.CacheAnalytics(ctx, query, limit)
}

// SiteTrafficAccessLogs groups a window by the current site hostname bindings.
func SiteTrafficAccessLogs(ctx context.Context, query model.OpenFlareAccessLogQuery, bindings []analyticsmodel.OpenFlareAccessLogSiteBinding) ([]analyticsmodel.OpenFlareAccessLogSiteTraffic, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.AccessLogs.SiteTraffic(ctx, query, bindings)
}

// ValueCountsAccessLogs groups logs by status_code, host, path, remote_addr, or user_agent.
func ValueCountsAccessLogs(ctx context.Context, query model.OpenFlareAccessLogQuery, column string, limit int) ([]analyticsmodel.OpenFlareAccessLogValueCount, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.AccessLogs.ValueCounts(ctx, query, column, limit)
}

// NodeAggregatesAccessLogs returns per-node request, error, and unique visitor aggregates for the window.
func NodeAggregatesAccessLogs(ctx context.Context, query model.OpenFlareAccessLogQuery) ([]analyticsmodel.OpenFlareAccessLogNodeAggregate, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.AccessLogs.NodeAggregates(ctx, query)
}

// NodePerformanceBuckets returns per-node bucketed traffic health and latency sums for the window.
func NodePerformanceBuckets(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogPerformanceBucket, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.AccessLogs.NodePerformanceBuckets(ctx, query, bucketSeconds)
}

// LatencyQuantiles returns P95 request latency across the window, per bucket, and per node.
func LatencyQuantiles(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return analyticsmodel.NodeAccessLogLatencyQuantiles{}, err
	}
	return s.AccessLogs.LatencyQuantiles(ctx, query, bucketSeconds)
}

// ListAccessLogRegionCounts returns per-region counts and latency averages for access logs.
func ListAccessLogRegionCounts(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareAccessLogRegionCount, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.AccessLogs.RegionCounts(ctx, nodeID, since, limit)
}

// ListAccessLogBuckets lists folded access log buckets.
func ListAccessLogBuckets(ctx context.Context, query model.OpenFlareAccessLogBucketQuery) ([]*model.OpenFlareAccessLogBucketRow, error) {
	filter := accessLogQueryFromBucket(query)
	bucketSeconds := int64(query.FoldMinutes * secondsPerMinute)
	if bucketSeconds <= 0 {
		bucketSeconds = defaultBucketSeconds
	}
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	partials, err := s.AccessLogs.BucketAggregates(ctx, filter, bucketSeconds)
	if err != nil {
		return nil, err
	}
	rows := make([]*model.OpenFlareAccessLogBucketRow, 0, len(partials))
	for _, partial := range partials {
		rows = append(rows, &model.OpenFlareAccessLogBucketRow{
			BucketEpoch:      partial.BucketEpoch,
			RequestCount:     partial.RequestCount,
			UniqueIPCount:    partial.UniqueIPCount,
			UniqueHostCount:  partial.UniqueHostCount,
			SuccessCount:     partial.SuccessCount,
			ClientErrorCount: partial.ClientErrorCount,
			ServerErrorCount: partial.ServerErrorCount,
			Status2xxCount:   partial.Status2xxCount,
			Status4xxCount:   partial.Status4xxCount,
			Status5xxCount:   partial.Status5xxCount,
			BytesSent:        partial.BytesSent,
			RequestLength:    partial.RequestLength,
		})
	}
	return rows, nil
}

// CountAccessLogBuckets counts folded access log buckets.
func CountAccessLogBuckets(ctx context.Context, query model.OpenFlareAccessLogBucketQuery) (int64, error) {
	filter := accessLogQueryFromBucket(query)
	bucketSeconds := int64(query.FoldMinutes * secondsPerMinute)
	if bucketSeconds <= 0 {
		bucketSeconds = defaultBucketSeconds
	}
	s, err := logstore.Active(ctx)
	if err != nil {
		return 0, err
	}
	return s.AccessLogs.CountBuckets(ctx, filter, bucketSeconds)
}

// ListAccessLogBucketIPs lists folded IP rows for a bucket window.
func ListAccessLogBucketIPs(ctx context.Context, query model.OpenFlareAccessLogBucketIPQuery) ([]*model.OpenFlareAccessLogBucketIPRow, error) {
	rows, err := buildAccessLogBucketIPRows(ctx, query)
	if err != nil {
		return nil, err
	}
	start, end := accessLogPaginateBounds(len(rows), query.Page, query.PageSize)
	if start >= len(rows) {
		return []*model.OpenFlareAccessLogBucketIPRow{}, nil
	}
	return rows[start:end], nil
}

// CountAccessLogBucketIPs counts folded IP rows for a bucket window.
func CountAccessLogBucketIPs(ctx context.Context, query model.OpenFlareAccessLogBucketIPQuery) (int64, error) {
	rows, err := buildAccessLogBucketIPRows(ctx, query)
	if err != nil {
		return 0, err
	}
	return int64(len(rows)), nil
}

// ListAccessLogIPSummaries lists aggregated client IP summaries.
func ListAccessLogIPSummaries(ctx context.Context, query model.OpenFlareAccessLogIPSummaryQuery, recentSince time.Time) ([]*analyticsmodel.NodeAccessLogIPSummary, error) {
	filter := accessLogQueryFromIPSummary(query)
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	partials, err := s.AccessLogs.IPSummaries(ctx, filter, recentSince)
	if err != nil {
		return nil, err
	}
	rows := make([]*analyticsmodel.NodeAccessLogIPSummary, 0, len(partials))
	for _, partial := range partials {
		remoteAddr := strings.TrimSpace(partial.RemoteAddr)
		if remoteAddr == "" {
			continue
		}
		rows = append(rows, &analyticsmodel.NodeAccessLogIPSummary{
			RemoteAddr:      remoteAddr,
			Region:          strings.TrimSpace(partial.Region),
			TotalRequests:   partial.TotalRequests,
			Success2xxCount: partial.Success2xxCount,
			SuccessRatio:    partial.SuccessRatio,
			BytesReceived:   partial.BytesReceived,
			BytesSent:       partial.BytesSent,
			RecentRequests:  0,
			LastSeenEpoch:   partial.LastSeenEpoch,
		})
	}
	return rows, nil
}

// CountAccessLogIPSummaries counts aggregated client IP summaries.
func CountAccessLogIPSummaries(ctx context.Context, query model.OpenFlareAccessLogIPSummaryQuery) (int64, error) {
	filter := accessLogQueryFromIPSummary(query)
	s, err := logstore.Active(ctx)
	if err != nil {
		return 0, err
	}
	return s.AccessLogs.CountIPSummaries(ctx, filter)
}

// ListAccessLogIPTrend lists request-count trend buckets for one client IP.
func ListAccessLogIPTrend(ctx context.Context, query model.OpenFlareAccessLogIPTrendQuery) ([]*analyticsmodel.NodeAccessLogIPTrend, error) {
	remoteAddr := strings.TrimSpace(query.RemoteAddr)
	if remoteAddr == "" {
		return []*analyticsmodel.NodeAccessLogIPTrend{}, nil
	}
	filter := model.OpenFlareAccessLogQuery{
		NodeID:     query.NodeID,
		RemoteAddr: remoteAddr,
		Host:       query.Host,
		Since:      query.Since,
	}
	bucketSeconds := int64(query.BucketMinutes * secondsPerMinute)
	if bucketSeconds <= 0 {
		bucketSeconds = defaultTrendBucketSeconds
	}
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.AccessLogs.IPTrend(ctx, filter, bucketSeconds)
	if err != nil {
		return nil, err
	}
	result := make([]*analyticsmodel.NodeAccessLogIPTrend, len(rows))
	for index, row := range rows {
		result[index] = &analyticsmodel.NodeAccessLogIPTrend{
			BucketEpoch:  row.BucketEpoch,
			RequestCount: row.RequestCount,
		}
	}
	return result, nil
}

// DeleteAccessLogsBefore deletes access logs recorded before cutoff.
func DeleteAccessLogsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return 0, err
	}
	return s.AccessLogs.DeleteBefore(ctx, cutoff)
}

func buildAccessLogBucketIPRows(ctx context.Context, query model.OpenFlareAccessLogBucketIPQuery) ([]*model.OpenFlareAccessLogBucketIPRow, error) {
	if query.BucketStartedAt.IsZero() {
		return []*model.OpenFlareAccessLogBucketIPRow{}, nil
	}
	foldMinutes := query.FoldMinutes
	if foldMinutes <= 0 {
		foldMinutes = defaultBucketFoldMinutes
	}
	bucketStartedAt := query.BucketStartedAt.UTC()
	filter := model.OpenFlareAccessLogQuery{
		NodeID:     query.NodeID,
		RemoteAddr: query.RemoteAddr,
		Host:       query.Host,
		Path:       query.Path,
		Since:      bucketStartedAt,
		Until:      bucketStartedAt.Add(time.Duration(foldMinutes) * time.Minute),
	}
	rows, err := queryAccessLogIPAggregateRows(ctx, filter, false)
	if err != nil {
		return nil, err
	}
	sortAccessLogBucketIPRows(rows, query.SortBy, query.SortOrder)
	return rows, nil
}

func queryAccessLogIPAggregateRows(ctx context.Context, filter model.OpenFlareAccessLogQuery, exactRemoteAddr bool) ([]*model.OpenFlareAccessLogBucketIPRow, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	partials, err := s.AccessLogs.IPAggregates(ctx, filter, exactRemoteAddr)
	if err != nil {
		return nil, err
	}
	rows := make([]*model.OpenFlareAccessLogBucketIPRow, 0, len(partials))
	for _, partial := range partials {
		remoteAddr := strings.TrimSpace(partial.RemoteAddr)
		if remoteAddr == "" {
			continue
		}
		rows = append(rows, &model.OpenFlareAccessLogBucketIPRow{
			RemoteAddr:       remoteAddr,
			RequestCount:     partial.RequestCount,
			SuccessCount:     partial.SuccessCount,
			ClientErrorCount: partial.ClientErrorCount,
			ServerErrorCount: partial.ServerErrorCount,
			LastSeenEpoch:    partial.LastSeenEpoch,
		})
	}
	return rows, nil
}

func accessLogQueryFromBucket(query model.OpenFlareAccessLogBucketQuery) model.OpenFlareAccessLogQuery {
	return model.OpenFlareAccessLogQuery{
		NodeID:     query.NodeID,
		RemoteAddr: query.RemoteAddr,
		Host:       query.Host,
		Hosts:      query.Hosts,
		Path:       query.Path,
		Since:      query.Since,
		Until:      query.Until,
		Page:       query.Page,
		PageSize:   query.PageSize,
		SortBy:     query.SortBy,
		SortOrder:  query.SortOrder,
	}
}

func accessLogQueryFromIPSummary(query model.OpenFlareAccessLogIPSummaryQuery) model.OpenFlareAccessLogQuery {
	return model.OpenFlareAccessLogQuery{
		NodeID:     query.NodeID,
		RemoteAddr: query.RemoteAddr,
		Host:       query.Host,
		Since:      query.Since,
		Until:      query.Until,
		Page:       query.Page,
		PageSize:   query.PageSize,
		SortBy:     query.SortBy,
		SortOrder:  query.SortOrder,
	}
}

func sortAccessLogBucketIPRows(items []*model.OpenFlareAccessLogBucketIPRow, sortBy string, sortOrder string) {
	desc := accessLogNormalizeSortOrder(sortOrder) != accessLogSortOrderAsc
	sort.Slice(items, func(i, j int) bool {
		left := items[i]
		right := items[j]
		if left == nil || right == nil {
			return left != nil
		}
		var compare int
		switch strings.TrimSpace(sortBy) {
		case "last_seen_at":
			compare = accessLogCompareInt64(left.LastSeenEpoch, right.LastSeenEpoch)
		case "remote_addr":
			compare = strings.Compare(left.RemoteAddr, right.RemoteAddr)
		default:
			compare = accessLogCompareInt64(left.RequestCount, right.RequestCount)
		}
		if compare == 0 {
			compare = accessLogCompareInt64(left.LastSeenEpoch, right.LastSeenEpoch)
		}
		if compare == 0 {
			compare = strings.Compare(left.RemoteAddr, right.RemoteAddr)
		}
		if desc {
			return compare > 0
		}
		return compare < 0
	})
}

func accessLogPaginateBounds(total int, page int, pageSize int) (int, int) {
	if page < 0 {
		page = 0
	}
	if pageSize <= 0 {
		return 0, total
	}
	start := min(page*pageSize, total)
	end := min(start+pageSize, total)
	return start, end
}

func accessLogNormalizeSortOrder(sortOrder string) string {
	if strings.EqualFold(strings.TrimSpace(sortOrder), accessLogSortOrderAsc) {
		return accessLogSortOrderAsc
	}
	return accessLogSortOrderDesc
}

func accessLogCompareInt64(left int64, right int64) int {
	switch {
	case left > right:
		return 1
	case left < right:
		return -1
	default:
		return 0
	}
}
