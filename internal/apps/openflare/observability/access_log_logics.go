// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package observability provides monitoring, metrics, and access log analysis for OpenFlare.
package observability

import (
	"context"
	"strconv"
	"strings"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	defaultAccessLogPageSize   = 20
	maxAccessLogPageSize       = 200
	defaultAccessLogSortBy     = "logged_at"
	defaultAccessLogSortOrder  = "desc"
	accessLogSortOrderAsc      = "asc"
	defaultAccessLogFoldMinute = 3
	defaultIPTrendHours        = 24
	defaultIPTrendBucketMinute = 30
	maxIPTrendHours            = 24 * 30
	nodeAccessLogRetentionDays = 90
	defaultAccessLogQueryDays  = 7
	accessLogFieldRemoteAddr   = "remote_addr"
	accessLogFieldRequestCount = "request_count"
)

var defaultAccessLogQueryWindow = defaultAccessLogQueryDays * 24 * time.Hour

// AccessLogQuery filters access log list queries.
type AccessLogQuery struct {
	NodeID      string   `json:"node_id"`
	RemoteAddr  string   `json:"remote_addr"`
	Host        string   `json:"host"`
	ExactHosts  []string `json:"-"`
	Path        string   `json:"path"`
	StatusCode  int      `json:"status_code"`
	Since       string   `json:"since"`
	Until       string   `json:"until"`
	Page        int      `json:"page"`
	PageSize    int      `json:"page_size"`
	SortBy      string   `json:"sort_by"`
	SortOrder   string   `json:"sort_order"`
	FoldMinutes int      `json:"fold_minutes"`
}

// AccessLogView is a single access log row (all business fields from of_node_access_logs).
type AccessLogView struct {
	ID            string    `json:"id"`
	NodeID        string    `json:"node_id"`
	NodeName      string    `json:"node_name"`
	LoggedAt      time.Time `json:"logged_at"`
	RemoteAddr    string    `json:"remote_addr"`
	Region        string    `json:"region"`
	Host          string    `json:"host"`
	Path          string    `json:"path"`
	UserAgent     string    `json:"user_agent"`
	CacheStatus   string    `json:"cache_status"`
	CacheReason   string    `json:"cache_reason,omitempty"`
	StatusCode    int       `json:"status_code"`
	BytesSent     int64     `json:"bytes_sent"`
	RequestLength int64     `json:"request_length"`
	RequestTimeMs int64     `json:"request_time_ms"`
	TCPRTTUs      uint32    `json:"tcp_rtt_us"`
	CreatedAt     time.Time `json:"created_at"`

	Failure *protocol.RequestFailure `json:"failure,omitempty"`
}

// AccessLogList is a paginated access log response.
type AccessLogList struct {
	Items       []AccessLogView `json:"items"`
	Page        int             `json:"page"`
	PageSize    int             `json:"page_size"`
	HasMore     bool            `json:"has_more"`
	TotalRecord int64           `json:"total_record"`
	TotalIP     int64           `json:"total_ip"`
}

// FoldedAccessLogView is a folded access log bucket.
type FoldedAccessLogView struct {
	BucketStartedAt  time.Time `json:"bucket_started_at"`
	RequestCount     int64     `json:"request_count"`
	UniqueIPCount    int64     `json:"unique_ip_count"`
	UniqueHostCount  int64     `json:"unique_host_count"`
	SuccessCount     int64     `json:"success_count"`
	ClientErrorCount int64     `json:"client_error_count"`
	ServerErrorCount int64     `json:"server_error_count"`
}

// FoldedAccessLogList is a paginated folded access log response.
type FoldedAccessLogList struct {
	Items       []FoldedAccessLogView `json:"items"`
	Page        int                   `json:"page"`
	PageSize    int                   `json:"page_size"`
	HasMore     bool                  `json:"has_more"`
	TotalBucket int64                 `json:"total_bucket"`
	TotalRecord int64                 `json:"total_record"`
	TotalIP     int64                 `json:"total_ip"`
	FoldMinutes int                   `json:"fold_minutes"`
}

// FoldedAccessLogIPQuery filters folded IP summary queries.
type FoldedAccessLogIPQuery struct {
	NodeID          string `json:"node_id"`
	RemoteAddr      string `json:"remote_addr"`
	Host            string `json:"host"`
	Path            string `json:"path"`
	BucketStartedAt string `json:"bucket_started_at"`
	FoldMinutes     int    `json:"fold_minutes"`
	Page            int    `json:"page"`
	PageSize        int    `json:"page_size"`
	SortBy          string `json:"sort_by"`
	SortOrder       string `json:"sort_order"`
}

// FoldedAccessLogIPView is a folded IP row.
type FoldedAccessLogIPView struct {
	RemoteAddr       string    `json:"remote_addr"`
	RequestCount     int64     `json:"request_count"`
	SuccessCount     int64     `json:"success_count"`
	ClientErrorCount int64     `json:"client_error_count"`
	ServerErrorCount int64     `json:"server_error_count"`
	LastSeenAt       time.Time `json:"last_seen_at"`
}

// FoldedAccessLogIPList is a paginated folded IP response.
type FoldedAccessLogIPList struct {
	Items           []FoldedAccessLogIPView `json:"items"`
	Page            int                     `json:"page"`
	PageSize        int                     `json:"page_size"`
	HasMore         bool                    `json:"has_more"`
	TotalIP         int64                   `json:"total_ip"`
	BucketStartedAt time.Time               `json:"bucket_started_at"`
	FoldMinutes     int                     `json:"fold_minutes"`
	SortBy          string                  `json:"sort_by"`
	SortOrder       string                  `json:"sort_order"`
}

// AccessLogIPSummaryQuery filters IP summary list queries.
type AccessLogIPSummaryQuery struct {
	NodeID     string `json:"node_id"`
	RemoteAddr string `json:"remote_addr"`
	Host       string `json:"host"`
	Hours      int    `json:"hours"`
	Since      string `json:"since"`
	Until      string `json:"until"`
	Page       int    `json:"page"`
	PageSize   int    `json:"page_size"`
	SortBy     string `json:"sort_by"`
	SortOrder  string `json:"sort_order"`
}

// AccessLogIPSummaryView is an IP summary row.
type AccessLogIPSummaryView struct {
	RemoteAddr      string  `json:"remote_addr"`
	Region          string  `json:"region"`
	TotalRequests   int64   `json:"total_requests"`
	Success2xxCount int64   `json:"success_2xx_count"`
	SuccessRatio    float64 `json:"success_ratio"`
	BytesReceived   int64   `json:"bytes_received"`
	BytesSent       int64   `json:"bytes_sent"`
	// RecentRequests is deprecated and always 0.
	RecentRequests int64     `json:"recent_requests"`
	LastSeenAt     time.Time `json:"last_seen_at"`
}

// AccessLogIPSummaryList is a paginated IP summary response.
type AccessLogIPSummaryList struct {
	Items     []AccessLogIPSummaryView `json:"items"`
	Page      int                      `json:"page"`
	PageSize  int                      `json:"page_size"`
	HasMore   bool                     `json:"has_more"`
	TotalIP   int64                    `json:"total_ip"`
	Hours     int                      `json:"hours"`
	Since     time.Time                `json:"since"`
	Until     time.Time                `json:"until,omitzero"`
	SortBy    string                   `json:"sort_by"`
	SortOrder string                   `json:"sort_order"`
}

// AccessLogIPTrendQuery filters IP trend queries.
type AccessLogIPTrendQuery struct {
	NodeID        string `json:"node_id"`
	RemoteAddr    string `json:"remote_addr"`
	Host          string `json:"host"`
	Hours         int    `json:"hours"`
	BucketMinutes int    `json:"bucket_minutes"`
}

// AccessLogIPTrendPoint is an IP trend bucket.
type AccessLogIPTrendPoint struct {
	BucketStartedAt time.Time `json:"bucket_started_at"`
	RequestCount    int64     `json:"request_count"`
}

// AccessLogIPTrendView is the IP trend response.
type AccessLogIPTrendView struct {
	RemoteAddr    string                  `json:"remote_addr"`
	Hours         int                     `json:"hours"`
	BucketMinutes int                     `json:"bucket_minutes"`
	Points        []AccessLogIPTrendPoint `json:"points"`
}

// AccessLogIPAnalysisQuery filters per-IP analysis queries.
type AccessLogIPAnalysisQuery struct {
	NodeID     string `json:"node_id"`
	RemoteAddr string `json:"remote_addr"`
	Host       string `json:"host"`
	Hours      int    `json:"hours"`
}

// AccessLogIPAnalysisSummary is headline totals for one IP.
type AccessLogIPAnalysisSummary struct {
	TotalRequests   int64 `json:"total_requests"`
	ErrorCount      int64 `json:"error_count"`
	BandwidthServed int64 `json:"bandwidth_served"`
	BytesReceived   int64 `json:"bytes_received"`
	UniqueHosts     int64 `json:"unique_hosts"`
	UniquePaths     int64 `json:"unique_paths"`
}

// AccessLogIPAnalysisView is per-IP analytics for the detail dialog.
type AccessLogIPAnalysisView struct {
	RemoteAddr    string                     `json:"remote_addr"`
	Hours         int                        `json:"hours"`
	GeneratedAt   time.Time                  `json:"generated_at"`
	Summary       AccessLogIPAnalysisSummary `json:"summary"`
	TopPaths      []DistributionItem         `json:"top_paths"`
	TopHosts      []DistributionItem         `json:"top_hosts"`
	StatusCodes   []DistributionItem         `json:"status_codes"`
	TopUserAgents []DistributionItem         `json:"top_user_agents"`
	DeviceTypes   []DistributionItem         `json:"device_types"`
	TopBrowsers   []DistributionItem         `json:"top_browsers"`
}

// AccessLogOverviewQuery filters access log overview queries.
type AccessLogOverviewQuery struct {
	NodeID        string   `json:"node_id"`
	Host          string   `json:"host"`
	Hosts         []string `json:"hosts"`
	Hours         int      `json:"hours"`
	BucketMinutes int      `json:"bucket_minutes"`
}

// AccessLogOverviewMetricPoint is a single overview trend bucket.
type AccessLogOverviewMetricPoint struct {
	BucketStartedAt time.Time `json:"bucket_started_at"`
	Value           int64     `json:"value"`
}

// AccessLogOverviewSummary is the headline totals for the overview window.
type AccessLogOverviewSummary struct {
	TotalRequests   int64 `json:"total_requests"`
	TotalVisits     int64 `json:"total_visits"`
	BandwidthServed int64 `json:"bandwidth_served"`
}

// AccessLogOverviewTrends groups sparkline/series data for the overview.
type AccessLogOverviewTrends struct {
	Requests  []AccessLogOverviewMetricPoint `json:"requests"`
	Visits    []AccessLogOverviewMetricPoint `json:"visits"`
	Bandwidth []AccessLogOverviewMetricPoint `json:"bandwidth"`
}

// AccessDistributionBreakdown groups path and client (UA) distributions.
type AccessDistributionBreakdown struct {
	TopPaths            []DistributionItem `json:"top_paths"`
	DeviceTypes         []DistributionItem `json:"device_types"`
	TopBrowsers         []DistributionItem `json:"top_browsers"`
	TopOperatingSystems []DistributionItem `json:"top_operating_systems"`
	TopUserAgents       []DistributionItem `json:"top_user_agents"`
}

// AccessLogOverview is the access-log analytics overview payload.
type AccessLogOverview struct {
	GeneratedAt         time.Time                `json:"generated_at"`
	Hours               int                      `json:"hours"`
	BucketMinutes       int                      `json:"bucket_minutes"`
	Summary             AccessLogOverviewSummary `json:"summary"`
	Trends              AccessLogOverviewTrends  `json:"trends"`
	TopPaths            []DistributionItem       `json:"top_paths"`
	TopHosts            []DistributionItem       `json:"top_hosts"`
	TopIPs              []DistributionItem       `json:"top_ips"`
	DeviceTypes         []DistributionItem       `json:"device_types"`
	TopBrowsers         []DistributionItem       `json:"top_browsers"`
	TopOperatingSystems []DistributionItem       `json:"top_operating_systems"`
	TopUserAgents       []DistributionItem       `json:"top_user_agents"`
	StatusCodes         []DistributionItem       `json:"status_codes"`
}

// RequestPressure contains the series and rankings used by the dashboard.
type RequestPressure struct {
	GeneratedAt time.Time
	BucketStart time.Time
	Buckets     [][2]int64 // Requests and unique IPs per bucket.
	TopHosts    []DistributionItem
	TopIPs      []DistributionItem
}

// GetRequestPressure reads only the trend and rankings the dashboard displays.
func GetRequestPressure(ctx context.Context, hours, bucketMinutes int, hosts []string) (*RequestPressure, error) {
	now := time.Now().UTC()
	query := model.OpenFlareAccessLogQuery{
		Hosts: normalizeAccessLogOverviewHosts(hosts),
		Since: now.Add(-time.Duration(hours) * time.Hour),
		Until: now,
	}
	start, buckets, err := readAccessLogOverviewBuckets(ctx, now, hours, bucketMinutes, query)
	if err != nil {
		return nil, err
	}
	topHosts, err := readValueCountDistribution(ctx, query, "host", accessLogOverviewTopLimit)
	if err != nil {
		return nil, err
	}
	topIPs, err := readValueCountDistribution(ctx, query, "remote_addr", accessLogOverviewTopLimit)
	if err != nil {
		return nil, err
	}
	values := make([][2]int64, len(buckets))
	for i, bucket := range buckets {
		if bucket != nil {
			values[i] = [2]int64{bucket.RequestCount, bucket.UniqueIPCount}
		}
	}
	return &RequestPressure{
		GeneratedAt: now,
		BucketStart: start,
		Buckets:     values,
		TopHosts:    topHosts,
		TopIPs:      topIPs,
	}, nil
}

// AccessLogCleanupInput is the cleanup request payload.
type AccessLogCleanupInput struct {
	RetentionDays int `json:"retention_days"`
}

// AccessLogCleanupResult is the cleanup response payload.
type AccessLogCleanupResult struct {
	RetentionDays int       `json:"retention_days"`
	DeletedCount  int64     `json:"deleted_count"`
	Cutoff        time.Time `json:"cutoff"`
}

const (
	defaultAccessLogOverviewHours         = 24
	maxAccessLogOverviewHours             = 24 * 30
	defaultAccessLogOverviewBucketMinutes = 60
	accessLogOverviewTopLimit             = 10
	accessLogOverviewUASampleLimit        = 200
)

// GetAccessLogOverview returns summary metrics, trends, and top rankings.
func GetAccessLogOverview(ctx context.Context, input AccessLogOverviewQuery) (*AccessLogOverview, error) {
	normalized := normalizeAccessLogOverviewQuery(input)
	now := time.Now().UTC()
	since := now.Add(-time.Duration(normalized.Hours) * time.Hour)
	query := model.OpenFlareAccessLogQuery{
		NodeID: normalized.NodeID,
		Host:   normalized.Host,
		Hosts:  normalized.Hosts,
		Since:  since,
		Until:  now,
	}

	summaryRow, err := cpobs.TrafficSummaryAccessLogs(ctx, query)
	if err != nil {
		return nil, err
	}

	requestPoints, visitPoints, bandwidthPoints := buildAccessLogOverviewTrends(
		ctx, now, normalized.Hours, normalized.BucketMinutes, query,
	)
	breakdown := buildAccessDistributionBreakdown(ctx, query)

	return &AccessLogOverview{
		GeneratedAt:   now,
		Hours:         normalized.Hours,
		BucketMinutes: normalized.BucketMinutes,
		Summary: AccessLogOverviewSummary{
			TotalRequests:   summaryRow.RequestCount,
			TotalVisits:     summaryRow.UniqueIPCount,
			BandwidthServed: summaryRow.BytesSent,
		},
		Trends: AccessLogOverviewTrends{
			Requests:  requestPoints,
			Visits:    visitPoints,
			Bandwidth: bandwidthPoints,
		},
		TopPaths:            breakdown.TopPaths,
		TopHosts:            valueCountDistribution(ctx, query, "host", accessLogOverviewTopLimit),
		TopIPs:              valueCountDistribution(ctx, query, "remote_addr", accessLogOverviewTopLimit),
		DeviceTypes:         breakdown.DeviceTypes,
		TopBrowsers:         breakdown.TopBrowsers,
		TopOperatingSystems: breakdown.TopOperatingSystems,
		TopUserAgents:       breakdown.TopUserAgents,
		StatusCodes:         valueCountDistribution(ctx, query, "status_code", accessLogOverviewTopLimit),
	}, nil
}

func normalizeAccessLogOverviewQuery(input AccessLogOverviewQuery) AccessLogOverviewQuery {
	hours := input.Hours
	if hours <= 0 {
		hours = defaultAccessLogOverviewHours
	}
	if hours > maxAccessLogOverviewHours {
		hours = maxAccessLogOverviewHours
	}
	bucketMinutes := normalizeAccessLogOverviewBucketMinutes(input.BucketMinutes)
	hosts := normalizeAccessLogOverviewHosts(input.Hosts)
	host := strings.TrimSpace(input.Host)
	if len(hosts) == 0 && host != "" {
		// Single host query uses Hosts exact-match for consistency with multi-select.
		hosts = []string{host}
		host = ""
	}
	if len(hosts) > 0 {
		host = ""
	}
	return AccessLogOverviewQuery{
		NodeID:        strings.TrimSpace(input.NodeID),
		Host:          host,
		Hosts:         hosts,
		Hours:         hours,
		BucketMinutes: bucketMinutes,
	}
}

func normalizeAccessLogOverviewBucketMinutes(value int) int {
	switch value {
	case 1, 3, 5, 60:
		return value
	default:
		return defaultAccessLogOverviewBucketMinutes
	}
}

func normalizeAccessLogOverviewHosts(hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(hosts))
	result := make([]string, 0, len(hosts))
	for _, host := range hosts {
		trimmed := strings.TrimSpace(host)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

func valueCountDistribution(
	ctx context.Context,
	query model.OpenFlareAccessLogQuery,
	column string,
	limit int,
) []DistributionItem {
	items, err := readValueCountDistribution(ctx, query, column, limit)
	if err != nil {
		logger.ErrorF(ctx, "[AccessLog] ValueCountsOpenFlareAccessLogs failed for column %s: %v", column, err)
		return []DistributionItem{}
	}
	return items
}

func readValueCountDistribution(ctx context.Context, query model.OpenFlareAccessLogQuery, column string, limit int) ([]DistributionItem, error) {
	rows, err := cpobs.ValueCountsAccessLogs(ctx, query, column, limit)
	if err != nil {
		return nil, err
	}
	items := make([]DistributionItem, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Value) == "" || row.Count <= 0 {
			continue
		}
		items = append(items, DistributionItem{Key: row.Value, Value: row.Count})
	}
	return items, nil
}

func buildAccessDistributionBreakdown(ctx context.Context, query model.OpenFlareAccessLogQuery) AccessDistributionBreakdown {
	deviceTypes, topBrowsers, topOSes, topUserAgents := buildAccessLogUADistributions(ctx, query)
	return AccessDistributionBreakdown{
		TopPaths:            valueCountDistribution(ctx, query, "path", accessLogOverviewTopLimit),
		DeviceTypes:         deviceTypes,
		TopBrowsers:         topBrowsers,
		TopOperatingSystems: topOSes,
		TopUserAgents:       topUserAgents,
	}
}

// BuildAccessDistributionBreakdown builds path and client distributions for the given window.
func BuildAccessDistributionBreakdown(ctx context.Context, since, until time.Time) AccessDistributionBreakdown {
	return buildAccessDistributionBreakdown(ctx, model.OpenFlareAccessLogQuery{
		Since: since,
		Until: until,
	})
}

func buildAccessLogUADistributions(
	ctx context.Context,
	query model.OpenFlareAccessLogQuery,
) (
	deviceTypes []DistributionItem,
	topBrowsers []DistributionItem,
	topOSes []DistributionItem,
	topUserAgents []DistributionItem,
) {
	uaRows := valueCountDistribution(ctx, query, "user_agent", accessLogOverviewUASampleLimit)
	if len(uaRows) == 0 {
		return []DistributionItem{}, []DistributionItem{}, []DistributionItem{}, []DistributionItem{}
	}

	deviceAcc := make(distributionAccumulator)
	browserAcc := make(distributionAccumulator)
	osAcc := make(distributionAccumulator)
	for _, row := range uaRows {
		ua := row.Key
		count := row.Value
		deviceAcc[analyticsmodel.ParseDeviceType(ua)] += count
		browserAcc[analyticsmodel.ParseBrowserName(ua)] += count
		osAcc[analyticsmodel.ParseOSName(ua)] += count
	}

	topUserAgents = make([]DistributionItem, 0, accessLogOverviewTopLimit)
	for _, row := range uaRows {
		if len(topUserAgents) >= accessLogOverviewTopLimit {
			break
		}
		topUserAgents = append(topUserAgents, row)
	}

	return toDistributionItems(deviceAcc, 0),
		toDistributionItems(browserAcc, accessLogOverviewTopLimit),
		toDistributionItems(osAcc, accessLogOverviewTopLimit),
		topUserAgents
}

func buildAccessLogOverviewTrends(
	ctx context.Context,
	now time.Time,
	hours int,
	bucketMinutes int,
	query model.OpenFlareAccessLogQuery,
) (
	requests []AccessLogOverviewMetricPoint,
	visits []AccessLogOverviewMetricPoint,
	bandwidth []AccessLogOverviewMetricPoint,
) {
	start, buckets, err := readAccessLogOverviewBuckets(ctx, now, hours, bucketMinutes, query)
	if err != nil && ctx.Err() == nil {
		logger.ErrorF(ctx, "[AccessLog] load overview buckets: %v", err)
	}
	requests = make([]AccessLogOverviewMetricPoint, len(buckets))
	visits = make([]AccessLogOverviewMetricPoint, len(buckets))
	bandwidth = make([]AccessLogOverviewMetricPoint, len(buckets))
	step := time.Duration(bucketMinutes) * time.Minute
	for index, row := range buckets {
		bucketAt := start.Add(time.Duration(index) * step)
		requests[index].BucketStartedAt = bucketAt
		visits[index].BucketStartedAt = bucketAt
		bandwidth[index].BucketStartedAt = bucketAt
		if row != nil {
			requests[index].Value = row.RequestCount
			visits[index].Value = row.UniqueIPCount
			bandwidth[index].Value = row.BytesSent
		}
	}
	return requests, visits, bandwidth
}

func readAccessLogOverviewBuckets(ctx context.Context, now time.Time, hours, bucketMinutes int, query model.OpenFlareAccessLogQuery) (time.Time, []*model.OpenFlareAccessLogBucketRow, error) {
	step := time.Duration(bucketMinutes) * time.Minute
	count := hours * 60 / bucketMinutes
	start := now.Truncate(step).Add(-time.Duration(count-1) * step)
	buckets := make([]*model.OpenFlareAccessLogBucketRow, count)
	rows, err := cpobs.ListAccessLogBuckets(ctx, model.OpenFlareAccessLogBucketQuery{
		NodeID:      query.NodeID,
		Host:        query.Host,
		Hosts:       query.Hosts,
		Since:       query.Since,
		Until:       query.Until,
		FoldMinutes: bucketMinutes,
		SortBy:      defaultAccessLogSortBy,
		SortOrder:   sortOrderAsc,
	})
	startEpoch := start.Unix()
	for _, row := range rows {
		if row == nil || row.BucketEpoch < startEpoch {
			continue
		}
		index := (row.BucketEpoch - startEpoch) / int64(step/time.Second)
		if index < int64(count) {
			buckets[index] = row
		}
	}
	return start, buckets, err
}

// ListAccessLogs returns paginated access logs.
func ListAccessLogs(ctx context.Context, input AccessLogQuery) (*AccessLogList, error) {
	normalized := normalizeAccessLogQuery(input)
	modelQuery, err := buildModelAccessLogQuery(normalized)
	if err != nil {
		return nil, err
	}
	logs, err := cpobs.ListAccessLogs(ctx, modelQuery)
	if err != nil {
		return nil, err
	}
	totalRecords, totalIPs, _, err := cpobs.CountAccessLogs(ctx, modelQuery)
	if err != nil {
		return nil, err
	}
	nodeNames, err := listNodeNameMap(ctx, logs)
	if err != nil {
		return nil, err
	}
	views := make([]AccessLogView, 0, len(logs))
	for _, item := range logs {
		if item == nil {
			continue
		}
		views = append(views, buildAccessLogView(item, nodeNames))
	}
	return &AccessLogList{
		Items:       views,
		Page:        normalized.Page,
		PageSize:    normalized.PageSize,
		HasMore:     int64((normalized.Page+1)*normalized.PageSize) < totalRecords,
		TotalRecord: totalRecords,
		TotalIP:     totalIPs,
	}, nil
}

func buildAccessLogView(item *model.OpenFlareAccessLog, nodeNames map[string]string) AccessLogView {
	var failure *protocol.RequestFailure
	if item.StatusCode >= 500 && item.StatusCode < 600 && item.ErrorReason != "" {
		failure = &protocol.RequestFailure{Reason: item.ErrorReason, Origin: item.ErrorOrigin, Attempts: item.OriginAttempts}
	}
	return AccessLogView{
		Failure:       failure,
		ID:            formatAccessLogID(item.ID),
		NodeID:        item.NodeID,
		NodeName:      nodeNames[item.NodeID],
		LoggedAt:      item.LoggedAt,
		RemoteAddr:    item.RemoteAddr,
		Region:        item.Region,
		Host:          item.Host,
		Path:          item.Path,
		UserAgent:     item.UserAgent,
		CacheStatus:   item.CacheStatus,
		CacheReason:   item.CacheReason,
		StatusCode:    item.StatusCode,
		BytesSent:     item.BytesSent,
		RequestLength: item.RequestLength,
		RequestTimeMs: item.RequestTimeMs,
		TCPRTTUs:      item.TCPRTTUs,
		CreatedAt:     item.CreatedAt,
	}
}

// ListFoldedAccessLogs returns paginated folded access logs.
func ListFoldedAccessLogs(ctx context.Context, input AccessLogQuery) (*FoldedAccessLogList, error) {
	normalized := normalizeAccessLogQuery(input)
	foldMinutes, err := normalizeFoldMinutes(normalized.FoldMinutes)
	if err != nil {
		return nil, err
	}
	modelQuery, err := buildModelAccessLogQuery(normalized)
	if err != nil {
		return nil, err
	}
	bucketQuery := model.OpenFlareAccessLogBucketQuery{
		NodeID:      modelQuery.NodeID,
		RemoteAddr:  modelQuery.RemoteAddr,
		Host:        modelQuery.Host,
		Path:        modelQuery.Path,
		Since:       modelQuery.Since,
		Until:       modelQuery.Until,
		Page:        normalized.Page,
		PageSize:    normalized.PageSize,
		SortBy:      normalizeFoldSortBy(input.SortBy),
		SortOrder:   normalized.SortOrder,
		FoldMinutes: foldMinutes,
	}
	items, err := cpobs.ListAccessLogBuckets(ctx, bucketQuery)
	if err != nil {
		return nil, err
	}
	totalBuckets, err := cpobs.CountAccessLogBuckets(ctx, bucketQuery)
	if err != nil {
		return nil, err
	}
	totalRecords, totalIPs, _, err := cpobs.CountAccessLogs(ctx, modelQuery)
	if err != nil {
		return nil, err
	}
	views := make([]FoldedAccessLogView, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		views = append(views, FoldedAccessLogView{
			BucketStartedAt:  time.Unix(item.BucketEpoch, 0).UTC(),
			RequestCount:     item.RequestCount,
			UniqueIPCount:    item.UniqueIPCount,
			UniqueHostCount:  item.UniqueHostCount,
			SuccessCount:     item.SuccessCount,
			ClientErrorCount: item.ClientErrorCount,
			ServerErrorCount: item.ServerErrorCount,
		})
	}
	return &FoldedAccessLogList{
		Items:       views,
		Page:        normalized.Page,
		PageSize:    normalized.PageSize,
		HasMore:     int64((normalized.Page+1)*normalized.PageSize) < totalBuckets,
		TotalBucket: totalBuckets,
		TotalRecord: totalRecords,
		TotalIP:     totalIPs,
		FoldMinutes: foldMinutes,
	}, nil
}

func limitDistributionItems(items []DistributionItem, limit int) []DistributionItem {
	if limit <= 0 || len(items) <= limit {
		return items
	}
	return items[:limit]
}

// CleanupAccessLogs removes access logs older than retention days.
func CleanupAccessLogs(ctx context.Context, input AccessLogCleanupInput) (*AccessLogCleanupResult, error) {
	if input.RetentionDays <= 0 || input.RetentionDays > nodeAccessLogRetentionDays {
		return nil, newValidationError("retention_days must be between 1 and 90")
	}
	cutoff := time.Now().UTC().Add(-time.Duration(input.RetentionDays) * 24 * time.Hour)
	deleted, err := cpobs.DeleteAccessLogsBefore(ctx, cutoff)
	if err != nil {
		return nil, err
	}
	return &AccessLogCleanupResult{
		RetentionDays: input.RetentionDays,
		DeletedCount:  deleted,
		Cutoff:        cutoff,
	}, nil
}

func buildModelAccessLogQuery(input AccessLogQuery) (model.OpenFlareAccessLogQuery, error) {
	since := defaultAccessLogSince()
	until := time.Now().UTC()
	if input.Since != "" || input.Until != "" {
		parsedSince, parsedUntil, err := resolveAccessLogWindow(input.Since, input.Until)
		if err != nil {
			return model.OpenFlareAccessLogQuery{}, err
		}
		since, until = parsedSince, parsedUntil
	}
	return model.OpenFlareAccessLogQuery{
		NodeID:     strings.TrimSpace(input.NodeID),
		RemoteAddr: strings.TrimSpace(input.RemoteAddr),
		Host:       strings.TrimSpace(input.Host),
		Hosts:      input.ExactHosts,
		Path:       strings.TrimSpace(input.Path),
		StatusCode: input.StatusCode,
		Since:      since,
		Until:      until,
		Page:       input.Page,
		PageSize:   input.PageSize,
		SortBy:     input.SortBy,
		SortOrder:  input.SortOrder,
	}, nil
}

// resolveAccessLogWindow 校验并解析 RFC3339 时间窗；since/until 必须成对提供，
// 且 until 需晚于 since。
func resolveAccessLogWindow(sinceRaw, untilRaw string) (time.Time, time.Time, error) {
	if sinceRaw == "" || untilRaw == "" {
		return time.Time{}, time.Time{}, newValidationError("since and until must be provided together")
	}
	parsedSince, err := time.Parse(time.RFC3339, sinceRaw)
	if err != nil {
		return time.Time{}, time.Time{}, newValidationError("invalid since timestamp; RFC3339 is required")
	}
	parsedUntil, err := time.Parse(time.RFC3339, untilRaw)
	if err != nil {
		return time.Time{}, time.Time{}, newValidationError("invalid until timestamp; RFC3339 is required")
	}
	if !parsedUntil.After(parsedSince) {
		return time.Time{}, time.Time{}, newValidationError("until must be later than since")
	}
	return parsedSince, parsedUntil, nil
}

func defaultAccessLogSince() time.Time {
	return time.Now().UTC().Add(-defaultAccessLogQueryWindow)
}

func listNodeNameMap(ctx context.Context, logs []*model.OpenFlareAccessLog) (map[string]string, error) {
	nodeIDs := make([]string, 0, len(logs))
	seen := make(map[string]struct{}, len(logs))
	for _, item := range logs {
		if item == nil || item.NodeID == "" {
			continue
		}
		if _, exists := seen[item.NodeID]; exists {
			continue
		}
		seen[item.NodeID] = struct{}{}
		nodeIDs = append(nodeIDs, item.NodeID)
	}
	if len(nodeIDs) == 0 {
		return map[string]string{}, nil
	}
	nodes, err := cpnode.ListNodesByNodeIDs(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string, len(nodes))
	for _, node := range nodes {
		result[node.NodeID] = node.Name
	}
	return result, nil
}

func normalizeAccessLogQuery(input AccessLogQuery) AccessLogQuery {
	return AccessLogQuery{
		NodeID:      strings.TrimSpace(input.NodeID),
		RemoteAddr:  strings.TrimSpace(input.RemoteAddr),
		Host:        strings.TrimSpace(input.Host),
		ExactHosts:  input.ExactHosts,
		Path:        strings.TrimSpace(input.Path),
		StatusCode:  input.StatusCode,
		Since:       strings.TrimSpace(input.Since),
		Until:       strings.TrimSpace(input.Until),
		Page:        normalizeAccessLogPage(input.Page),
		PageSize:    normalizeAccessLogPageSize(input.PageSize),
		SortBy:      normalizeAccessLogSortBy(input.SortBy),
		SortOrder:   normalizeAccessLogSortOrder(input.SortOrder),
		FoldMinutes: input.FoldMinutes,
	}
}

func normalizeAccessLogPage(page int) int {
	if page < 0 {
		return 0
	}
	return page
}

func normalizeAccessLogPageSize(pageSize int) int {
	if pageSize <= 0 {
		return defaultAccessLogPageSize
	}
	if pageSize > maxAccessLogPageSize {
		return maxAccessLogPageSize
	}
	return pageSize
}

func normalizeAccessLogSortBy(sortBy string) string {
	switch strings.TrimSpace(sortBy) {
	case "status_code", accessLogFieldRemoteAddr, "host", "path":
		return strings.TrimSpace(sortBy)
	default:
		return defaultAccessLogSortBy
	}
}

func normalizeAccessLogSortOrder(sortOrder string) string {
	if strings.EqualFold(strings.TrimSpace(sortOrder), accessLogSortOrderAsc) {
		return accessLogSortOrderAsc
	}
	return defaultAccessLogSortOrder
}

func normalizeFoldSortBy(sortBy string) string {
	switch strings.TrimSpace(sortBy) {
	case accessLogFieldRequestCount:
		return accessLogFieldRequestCount
	default:
		return "bucket_started_at"
	}
}

func formatAccessLogID(id uint64) string {
	return strconv.FormatUint(id, 10)
}
