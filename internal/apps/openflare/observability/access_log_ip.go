// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package observability provides monitoring, metrics, and access log analysis for OpenFlare.
package observability

import (
	"context"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

// ListFoldedAccessLogIPs returns paginated folded IP summaries.
func ListFoldedAccessLogIPs(ctx context.Context, input FoldedAccessLogIPQuery) (*FoldedAccessLogIPList, error) {
	normalized, bucketStartedAt, err := normalizeFoldedAccessLogIPQuery(input)
	if err != nil {
		return nil, err
	}
	modelQuery := model.OpenFlareAccessLogBucketIPQuery{
		NodeID:          normalized.NodeID,
		RemoteAddr:      normalized.RemoteAddr,
		Host:            normalized.Host,
		Path:            normalized.Path,
		BucketStartedAt: bucketStartedAt,
		FoldMinutes:     normalized.FoldMinutes,
		Page:            normalized.Page,
		PageSize:        normalized.PageSize,
		SortBy:          normalized.SortBy,
		SortOrder:       normalized.SortOrder,
	}
	items, err := repository.ListOpenFlareAccessLogBucketIPs(ctx, modelQuery)
	if err != nil {
		return nil, err
	}
	totalIP, err := repository.CountOpenFlareAccessLogBucketIPs(ctx, modelQuery)
	if err != nil {
		return nil, err
	}
	views := make([]FoldedAccessLogIPView, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		views = append(views, FoldedAccessLogIPView{
			RemoteAddr:       item.RemoteAddr,
			RequestCount:     item.RequestCount,
			SuccessCount:     item.SuccessCount,
			ClientErrorCount: item.ClientErrorCount,
			ServerErrorCount: item.ServerErrorCount,
			LastSeenAt:       time.Unix(item.LastSeenEpoch, 0).UTC(),
		})
	}
	return &FoldedAccessLogIPList{
		Items:           views,
		Page:            normalized.Page,
		PageSize:        normalized.PageSize,
		HasMore:         int64((normalized.Page+1)*normalized.PageSize) < totalIP,
		TotalIP:         totalIP,
		BucketStartedAt: bucketStartedAt,
		FoldMinutes:     normalized.FoldMinutes,
		SortBy:          normalized.SortBy,
		SortOrder:       normalized.SortOrder,
	}, nil
}

// ListAccessLogIPSummaries returns paginated IP summaries.
func ListAccessLogIPSummaries(ctx context.Context, input AccessLogIPSummaryQuery) (*AccessLogIPSummaryList, error) {
	normalized, since, until, err := normalizeAccessLogIPSummaryQuery(input)
	if err != nil {
		return nil, err
	}
	query := model.OpenFlareAccessLogIPSummaryQuery{
		NodeID:     strings.TrimSpace(normalized.NodeID),
		RemoteAddr: strings.TrimSpace(normalized.RemoteAddr),
		Host:       strings.TrimSpace(normalized.Host),
		Since:      since,
		Until:      until,
		Page:       normalized.Page,
		PageSize:   normalized.PageSize,
		SortBy:     normalized.SortBy,
		SortOrder:  normalized.SortOrder,
	}
	items, err := repository.ListOpenFlareAccessLogIPSummaries(ctx, query, time.Time{})
	if err != nil {
		return nil, err
	}
	totalIP, err := repository.CountOpenFlareAccessLogIPSummaries(ctx, query)
	if err != nil {
		return nil, err
	}
	views := make([]AccessLogIPSummaryView, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		views = append(views, AccessLogIPSummaryView{
			RemoteAddr:      item.RemoteAddr,
			Region:          item.Region,
			TotalRequests:   item.TotalRequests,
			Success2xxCount: item.Success2xxCount,
			SuccessRatio:    item.SuccessRatio,
			BytesReceived:   item.BytesReceived,
			BytesSent:       item.BytesSent,
			RecentRequests:  0,
			LastSeenAt:      time.Unix(item.LastSeenEpoch, 0).UTC(),
		})
	}
	return &AccessLogIPSummaryList{
		Items:     views,
		Page:      normalized.Page,
		PageSize:  normalized.PageSize,
		HasMore:   int64((normalized.Page+1)*normalized.PageSize) < totalIP,
		TotalIP:   totalIP,
		Hours:     normalized.Hours,
		Since:     since,
		Until:     until,
		SortBy:    normalized.SortBy,
		SortOrder: normalized.SortOrder,
	}, nil
}

// GetAccessLogIPTrend returns IP request trend points.
func GetAccessLogIPTrend(ctx context.Context, input AccessLogIPTrendQuery) (*AccessLogIPTrendView, error) {
	normalized, err := normalizeAccessLogIPTrendQuery(input)
	if err != nil {
		return nil, err
	}
	points, err := repository.ListOpenFlareAccessLogIPTrend(ctx, model.OpenFlareAccessLogIPTrendQuery{
		NodeID:        strings.TrimSpace(normalized.NodeID),
		RemoteAddr:    strings.TrimSpace(normalized.RemoteAddr),
		Host:          strings.TrimSpace(normalized.Host),
		Since:         time.Now().UTC().Add(-time.Duration(normalized.Hours) * time.Hour),
		BucketMinutes: normalized.BucketMinutes,
	})
	if err != nil {
		return nil, err
	}
	pointMap := make(map[int64]int64, len(points))
	for _, item := range points {
		if item == nil {
			continue
		}
		pointMap[item.BucketEpoch] = item.RequestCount
	}
	bucketDuration := time.Duration(normalized.BucketMinutes) * time.Minute
	start := time.Now().UTC().Add(-time.Duration(normalized.Hours) * time.Hour).Truncate(bucketDuration)
	end := time.Now().UTC().Truncate(bucketDuration)
	views := make([]AccessLogIPTrendPoint, 0, int(end.Sub(start)/bucketDuration)+1)
	for cursor := start; !cursor.After(end); cursor = cursor.Add(bucketDuration) {
		views = append(views, AccessLogIPTrendPoint{
			BucketStartedAt: cursor,
			RequestCount:    pointMap[cursor.Unix()],
		})
	}
	return &AccessLogIPTrendView{
		RemoteAddr:    normalized.RemoteAddr,
		Hours:         normalized.Hours,
		BucketMinutes: normalized.BucketMinutes,
		Points:        views,
	}, nil
}

// GetAccessLogIPAnalysis returns per-IP summary and rankings.
func GetAccessLogIPAnalysis(ctx context.Context, input AccessLogIPAnalysisQuery) (*AccessLogIPAnalysisView, error) {
	normalized, err := normalizeAccessLogIPAnalysisQuery(input)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	since := now.Add(-time.Duration(normalized.Hours) * time.Hour)
	query := model.OpenFlareAccessLogQuery{
		NodeID:     normalized.NodeID,
		RemoteAddr: normalized.RemoteAddr,
		Host:       normalized.Host,
		Since:      since,
		Until:      now,
	}

	summaryRow, err := repository.TrafficSummaryOpenFlareAccessLogs(ctx, query)
	if err != nil {
		return nil, err
	}
	allPaths := valueCountDistribution(ctx, query, "path", 0)
	allHosts := valueCountDistribution(ctx, query, "host", 0)
	topPaths := limitDistributionItems(allPaths, accessLogOverviewTopLimit)
	topHosts := limitDistributionItems(allHosts, accessLogOverviewTopLimit)
	statusCodes := valueCountDistribution(ctx, query, "status_code", accessLogOverviewTopLimit)
	topUserAgents := valueCountDistribution(ctx, query, "user_agent", accessLogOverviewTopLimit)
	deviceTypes, topBrowsers, _, _ := buildAccessLogUADistributions(ctx, query)

	return &AccessLogIPAnalysisView{
		RemoteAddr:  normalized.RemoteAddr,
		Hours:       normalized.Hours,
		GeneratedAt: now,
		Summary: AccessLogIPAnalysisSummary{
			TotalRequests:   summaryRow.RequestCount,
			ErrorCount:      summaryRow.ErrorCount,
			BandwidthServed: summaryRow.BytesSent,
			BytesReceived:   summaryRow.RequestLength,
			UniqueHosts:     int64(len(allHosts)),
			UniquePaths:     int64(len(allPaths)),
		},
		TopPaths:      topPaths,
		TopHosts:      topHosts,
		StatusCodes:   statusCodes,
		TopUserAgents: topUserAgents,
		DeviceTypes:   deviceTypes,
		TopBrowsers:   topBrowsers,
	}, nil
}

func normalizeAccessLogIPAnalysisQuery(input AccessLogIPAnalysisQuery) (AccessLogIPAnalysisQuery, error) {
	remoteAddr := strings.TrimSpace(input.RemoteAddr)
	if remoteAddr == "" {
		return AccessLogIPAnalysisQuery{}, newValidationError("remote_addr must not be empty")
	}
	hours := input.Hours
	if hours <= 0 {
		hours = defaultIPTrendHours
	}
	if hours > maxIPTrendHours {
		hours = maxIPTrendHours
	}
	return AccessLogIPAnalysisQuery{
		NodeID:     strings.TrimSpace(input.NodeID),
		RemoteAddr: remoteAddr,
		Host:       strings.TrimSpace(input.Host),
		Hours:      hours,
	}, nil
}

func normalizeAccessLogIPSummaryQuery(input AccessLogIPSummaryQuery) (AccessLogIPSummaryQuery, time.Time, time.Time, error) {
	sinceRaw := strings.TrimSpace(input.Since)
	untilRaw := strings.TrimSpace(input.Until)
	since, until, hours, err := resolveAccessLogIPSummaryWindow(sinceRaw, untilRaw, input.Hours)
	if err != nil {
		return AccessLogIPSummaryQuery{}, time.Time{}, time.Time{}, err
	}

	return AccessLogIPSummaryQuery{
		NodeID:     strings.TrimSpace(input.NodeID),
		RemoteAddr: strings.TrimSpace(input.RemoteAddr),
		Host:       strings.TrimSpace(input.Host),
		Hours:      hours,
		Since:      sinceRaw,
		Until:      untilRaw,
		Page:       normalizeAccessLogPage(input.Page),
		PageSize:   normalizeAccessLogPageSize(input.PageSize),
		SortBy:     normalizeIPSummarySortBy(input.SortBy),
		SortOrder:  normalizeAccessLogSortOrder(input.SortOrder),
	}, since, until, nil
}

func resolveAccessLogIPSummaryWindow(sinceRaw, untilRaw string, hours int) (time.Time, time.Time, int, error) {
	if sinceRaw == "" && untilRaw == "" {
		if hours <= 0 {
			hours = defaultAccessLogQueryDays * 24
		}
		if hours > maxAccessLogOverviewHours {
			hours = maxAccessLogOverviewHours
		}
		until := time.Now().UTC()
		return until.Add(-time.Duration(hours) * time.Hour), until, hours, nil
	}
	if sinceRaw == "" || untilRaw == "" {
		return time.Time{}, time.Time{}, 0, newValidationError("since and until must be provided together")
	}
	parsedSince, err := time.Parse(time.RFC3339, sinceRaw)
	if err != nil {
		return time.Time{}, time.Time{}, 0, newValidationError("since must be an RFC3339 timestamp")
	}
	parsedUntil, err := time.Parse(time.RFC3339, untilRaw)
	if err != nil {
		return time.Time{}, time.Time{}, 0, newValidationError("until must be an RFC3339 timestamp")
	}
	since := parsedSince.UTC()
	until := parsedUntil.UTC()
	if !until.After(since) {
		return time.Time{}, time.Time{}, 0, newValidationError("until must be later than since")
	}
	if until.Sub(since) > time.Duration(maxAccessLogOverviewHours)*time.Hour {
		return time.Time{}, time.Time{}, 0, newValidationError("time range must not exceed 30 days")
	}
	hours = int(until.Sub(since).Hours())
	if hours <= 0 {
		hours = 1
	}
	return since, until, hours, nil
}

func normalizeFoldedAccessLogIPQuery(input FoldedAccessLogIPQuery) (FoldedAccessLogIPQuery, time.Time, error) {
	foldMinutes, err := normalizeFoldMinutes(input.FoldMinutes)
	if err != nil {
		return FoldedAccessLogIPQuery{}, time.Time{}, err
	}
	bucketStartedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(input.BucketStartedAt))
	if err != nil {
		return FoldedAccessLogIPQuery{}, time.Time{}, newValidationError("bucket_started_at must be an RFC3339 timestamp")
	}
	normalizedSortBy := strings.TrimSpace(input.SortBy)
	switch normalizedSortBy {
	case "last_seen_at", accessLogFieldRemoteAddr:
	default:
		normalizedSortBy = accessLogFieldRequestCount
	}
	return FoldedAccessLogIPQuery{
		NodeID:          strings.TrimSpace(input.NodeID),
		RemoteAddr:      strings.TrimSpace(input.RemoteAddr),
		Host:            strings.TrimSpace(input.Host),
		Path:            strings.TrimSpace(input.Path),
		BucketStartedAt: strings.TrimSpace(input.BucketStartedAt),
		FoldMinutes:     foldMinutes,
		Page:            normalizeAccessLogPage(input.Page),
		PageSize:        normalizeAccessLogPageSize(input.PageSize),
		SortBy:          normalizedSortBy,
		SortOrder:       normalizeAccessLogSortOrder(input.SortOrder),
	}, bucketStartedAt.UTC(), nil
}

func normalizeAccessLogIPTrendQuery(input AccessLogIPTrendQuery) (AccessLogIPTrendQuery, error) {
	remoteAddr := strings.TrimSpace(input.RemoteAddr)
	if remoteAddr == "" {
		return AccessLogIPTrendQuery{}, newValidationError("remote_addr must not be empty")
	}
	hours := input.Hours
	if hours <= 0 {
		hours = defaultIPTrendHours
	}
	if hours > maxIPTrendHours {
		hours = maxIPTrendHours
	}
	bucketMinutes := input.BucketMinutes
	if bucketMinutes <= 0 {
		bucketMinutes = defaultIPTrendBucketMinute
	}
	switch bucketMinutes {
	case 5, 10, 15, 30, 60:
	default:
		return AccessLogIPTrendQuery{}, newValidationError("bucket_minutes must be 5, 10, 15, 30 or 60")
	}
	return AccessLogIPTrendQuery{
		NodeID:        strings.TrimSpace(input.NodeID),
		RemoteAddr:    remoteAddr,
		Host:          strings.TrimSpace(input.Host),
		Hours:         hours,
		BucketMinutes: bucketMinutes,
	}, nil
}

func normalizeIPSummarySortBy(sortBy string) string {
	switch strings.TrimSpace(sortBy) {
	case "request_length", "bytes_received":
		return "request_length"
	case "bytes_sent", "success_ratio", "last_seen_at", accessLogFieldRemoteAddr:
		return strings.TrimSpace(sortBy)
	default:
		return "total_requests"
	}
}

func normalizeFoldMinutes(value int) (int, error) {
	if value <= 0 {
		return defaultAccessLogFoldMinute, nil
	}
	switch value {
	case 3, 5:
		return value, nil
	default:
		return 0, newValidationError("fold_minutes must be 3 or 5")
	}
}
