// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

const (
	sortOrderDesc = "DESC"
	sortOrderAsc  = "ASC"
)

func normalizeSortDirection(sortOrder string) string {
	if strings.EqualFold(strings.TrimSpace(sortOrder), "asc") {
		return sortOrderAsc
	}
	return sortOrderDesc
}

func sanitizeNonNegativeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return math.Round(v*latencyRoundScale) / latencyRoundScale
}

// AccessRows projects application records into the same rows used for
// batch delivery and recovery. The caller owns the resulting slice.
func AccessRows(records []*model.OpenFlareAccessLog) []analyticsmodel.NodeAccessLog {
	rows := make([]analyticsmodel.NodeAccessLog, 0, len(records))
	for _, r := range records {
		if r == nil {
			continue
		}
		rows = append(rows, toAnalyticsNodeAccessLog(r))
	}
	return rows
}

// enqueueObservability 可观测事件通用异步入队逻辑（PG/SQLite/CH 共用）。
func enqueueObservability[M any, A any](
	ctx context.Context,
	ensureWritable func(context.Context) error,
	record *M,
	convert func(*M) A,
	selectHook func(ObservabilityHooks) func(A),
) error {
	if record == nil {
		return nil
	}
	if err := ensureWritable(ctx); err != nil {
		return err
	}
	if h := selectHook(currentObservabilityHooks()); h != nil {
		h(convert(record))
	}
	return nil
}

// toNodeAccessLogFilter 由 model 查询 DTO 转为 analytics 过滤结构。
func toNodeAccessLogFilter(query model.OpenFlareAccessLogQuery) analyticsmodel.NodeAccessLogFilter {
	return analyticsmodel.NodeAccessLogFilter{
		HTTPMethod: query.HTTPMethod, DetailState: query.DetailState, DetailLiveAtUnixUs: query.DetailLiveAtUnixUs, MatchedRuleID: query.MatchedRuleID,
		ID:              query.ID,
		ExactHost:       query.ExactHost,
		SiteRouteID:     query.SiteRouteID,
		RequestID:       query.RequestID,
		NodeID:          query.NodeID,
		RemoteAddrRange: query.RemoteAddrRange,
		RemoteAddr:      query.RemoteAddr,
		ExactRemoteAddr: query.ExactRemoteAddr,
		WAFAction:       query.WAFAction,
		Host:            query.Host,
		Hosts:           query.Hosts,
		Path:            query.Path,
		StatusCode:      query.StatusCode,
		StatusClass:     query.StatusClass,
		Since:           query.Since,
		Until:           query.Until,
		Page:            query.Page,
		PageSize:        query.PageSize,
		SortBy:          query.SortBy,
		SortOrder:       query.SortOrder,
	}
}

// normalizeNodeAccessLogHosts 对 hosts 归一化：trim + lowercase + 去重去空。
func normalizeNodeAccessLogHosts(hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(hosts))
	result := make([]string, 0, len(hosts))
	for _, host := range hosts {
		trimmed := strings.ToLower(strings.TrimSpace(host))
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

type nodeAccessLogFilterDialect struct {
	database      string
	requestIDExpr string
	lowerHostExpr string
	likeOp        string
	inSliceArg    bool
	clickhouse    bool
	emptyClause   string
}

func appendAccessWindow(parts []string, args []any, f analyticsmodel.NodeAccessLogFilter, d nodeAccessLogFilterDialect) ([]string, []any) {
	if !f.Since.IsZero() {
		param := "?"
		var boundary any = f.Since.UTC()
		if d.clickhouse {
			param, boundary = chLogTimeParam, chLogTimeBoundary(f.Since)
		}
		parts = append(parts, "logged_at >= "+param)
		args = append(args, boundary)
	}
	if !f.Until.IsZero() {
		param := "?"
		var boundary any = f.Until.UTC()
		if d.clickhouse {
			param, boundary = chLogTimeParam, chLogTimeBoundary(f.Until)
		}
		parts = append(parts, "logged_at < "+param)
		args = append(args, boundary)
	}
	return parts, args
}

// Use bounded, identity-matched semijoins: one row per request even when
// several events match. Never select a detail payload merely to filter.
func appendInvestigationFilters(parts []string, args []any, f analyticsmodel.NodeAccessLogFilter, d nodeAccessLogFilterDialect) ([]string, []any) {
	if f.HTTPMethod != "" {
		parts = append(parts, "http_method = ?")
		args = append(args, f.HTTPMethod)
	}
	if f.DetailState != "" {
		parts = append(parts, "detail_state = ?")
		args = append(args, f.DetailState)
	}
	if f.ExactHost != "" {
		parts = append(parts, "host = ?")
		args = append(args, f.ExactHost)
	}
	if f.SiteRouteID != nil {
		parts = append(parts, "site_route_id = ?")
		args = append(args, *f.SiteRouteID)
	}
	if f.MatchedRuleID > 0 {
		sub, bind := appendAccessWindow([]string{"rule_id = ?"}, []any{f.MatchedRuleID}, f, d)
		parts = append(parts, "(id, logged_at, request_id, node_id) IN (SELECT access_log_id, logged_at, request_id, node_id FROM of_request_security_events WHERE "+strings.Join(sub, " AND ")+")")
		args = append(args, bind...)
	}
	if f.DetailLiveAtUnixUs > 0 {
		sub, bind := appendAccessWindow([]string{"expires_at_unix_us > ?"}, []any{f.DetailLiveAtUnixUs}, f, d)
		parts = append(parts, "detail_state = 'collected' AND (id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum) IN (SELECT access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum FROM of_request_details WHERE "+strings.Join(sub, " AND ")+")")
		args = append(args, bind...)
	}
	return parts, args
}

func buildNodeAccessLogFilterWithDialect(f analyticsmodel.NodeAccessLogFilter, d nodeAccessLogFilterDialect) (string, []any) {
	parts := make([]string, 0, nodeAccessLogFilterClauseCapacity)
	args := make([]any, 0, nodeAccessLogFilterClauseCapacity)

	if f.ID != 0 {
		parts = append(parts, "id = ?")
		args = append(args, f.ID)
	}
	if f.RequestID != "" {
		parts = append(parts, d.requestIDExpr)
		args = append(args, f.RequestID)
	}
	if nodeID := strings.TrimSpace(f.NodeID); nodeID != "" {
		parts = append(parts, "node_id = ?")
		args = append(args, nodeID)
	}
	if remoteAddr := strings.TrimSpace(f.RemoteAddr); remoteAddr != "" {
		if f.ExactRemoteAddr {
			parts = append(parts, "remote_addr = ?")
			args = append(args, remoteAddr)
		} else {
			parts = append(parts, "remote_addr "+d.likeOp)
			args = append(args, util.EscapeLike(remoteAddr)+"%")
		}
	}
	if f.RemoteAddrRange != nil {
		part, bound := requestIPRangePredicate(d.database, *f.RemoteAddrRange)
		parts = append(parts, part)
		args = append(args, bound...)
	}
	parts, args = appendWAFLogFilter(parts, args, f.WAFAction)
	parts, args = appendInvestigationFilters(parts, args, f, d)

	hosts := normalizeNodeAccessLogHosts(f.Hosts)
	if len(hosts) > 0 {
		parts, args = appendHostsFilter(parts, args, hosts, d)
	} else if host := strings.TrimSpace(f.Host); host != "" {
		parts = append(parts, "host "+d.likeOp)
		args = append(args, util.EscapeLike(host)+"%")
	}

	if path := strings.TrimSpace(f.Path); path != "" {
		parts = append(parts, "path "+d.likeOp)
		args = append(args, util.EscapeLike(path)+"%")
	}
	if f.StatusCode > 0 {
		parts = append(parts, "status_code = ?")
		args = append(args, f.StatusCode)
	}
	if f.StatusClass >= 1 && f.StatusClass <= 5 {
		parts = append(parts, "status_code >= ? AND status_code < ?")
		args = append(args, f.StatusClass*100, (f.StatusClass+1)*100)
	}
	parts, args = appendAccessWindow(parts, args, f, d)
	if len(parts) == 0 {
		return d.emptyClause, nil
	}
	return strings.Join(parts, " AND "), args
}

func appendHostsFilter(parts []string, args []any, hosts []string, d nodeAccessLogFilterDialect) ([]string, []any) {
	hostParts := make([]string, 0, len(hosts))
	var exactHosts []string
	for _, host := range hosts {
		if suffix, wildcard := strings.CutPrefix(host, "*."); wildcard && suffix != "" {
			// 与 CH/GORM 对齐：非空子域名，可跨多层，但不匹配 suffix 根自身。
			hostParts = append(hostParts, "("+d.lowerHostExpr+" "+d.likeOp+" AND trim(host) NOT LIKE '%..%' AND trim(host) NOT LIKE '.%')")
			args = append(args, "_%."+util.EscapeLike(suffix))
			continue
		}
		exactHosts = append(exactHosts, host)
	}
	if len(exactHosts) > 0 {
		if d.inSliceArg {
			hostParts = append(hostParts, d.lowerHostExpr+" IN ?")
			args = append(args, exactHosts)
		} else {
			placeholders := make([]string, len(exactHosts))
			for i, h := range exactHosts {
				placeholders[i] = "?"
				args = append(args, h)
			}
			hostParts = append(hostParts, d.lowerHostExpr+" IN ("+strings.Join(placeholders, ", ")+")")
		}
	}
	hostClause := strings.Join(hostParts, " OR ")
	if len(hostParts) > 1 {
		hostClause = "(" + hostClause + ")"
	}
	return append(parts, hostClause), args
}

// toAnalyticsNodeAccessLog 将业务模型转为 analytics 落库模型（含 math 边界保护）。
func toAnalyticsNodeAccessLog(record *model.OpenFlareAccessLog) analyticsmodel.NodeAccessLog {
	var bytesSent uint64
	if record.BytesSent > 0 {
		bytesSent = uint64(record.BytesSent)
	}
	var requestLength uint64
	if record.RequestLength > 0 {
		requestLength = uint64(record.RequestLength)
	}
	var requestTimeMs uint32
	if record.RequestTimeMs > 0 && record.RequestTimeMs <= int64(math.MaxUint32) {
		requestTimeMs = uint32(record.RequestTimeMs)
	}
	statusCode := record.StatusCode
	switch {
	case statusCode > math.MaxInt32:
		statusCode = math.MaxInt32
	case statusCode < math.MinInt32:
		statusCode = math.MinInt32
	}
	return analyticsmodel.NodeAccessLog{
		RequestID:           record.RequestID,
		StartedAtUnixUs:     record.StartedAtUnixUs,
		PeerAddr:            record.PeerAddr,
		ClientIPSource:      record.ClientIPSource,
		SiteRouteID:         record.SiteRouteID,
		SiteReleaseSequence: record.SiteReleaseSequence,
		SitePayloadChecksum: record.SitePayloadChecksum,
		DetectionCount:      record.DetectionCount,
		DetectionsTruncated: record.DetectionsTruncated,
		DetailState:         record.DetailState,
		HTTPMethod:          record.HTTPMethod,
		PendingDetail:       record.PendingDetail,
		SecurityEvents:      record.SecurityEvents,

		ID:             record.ID,
		NodeID:         record.NodeID,
		LoggedAt:       record.LoggedAt,
		RemoteAddr:     record.RemoteAddr,
		Region:         record.Region,
		Host:           record.Host,
		Path:           record.Path,
		UserAgent:      record.UserAgent,
		WAFAction:      record.WAFAction,
		WAFAudit:       record.WAFAudit,
		CacheStatus:    record.CacheStatus,
		CacheReason:    record.CacheReason,
		OriginFetched:  record.OriginFetched,
		OriginBytes:    record.OriginBytes,
		StatusCode:     int32(statusCode),
		BytesSent:      bytesSent,
		RequestLength:  requestLength,
		RequestTimeMs:  requestTimeMs,
		ClientASN:      record.ClientASN,
		TCPRTTUs:       record.TCPRTTUs,
		OriginTCPRTTUs: record.OriginTCPRTTUs,
		ErrorReason:    record.ErrorReason,
		ErrorOrigin:    record.ErrorOrigin,
		OriginAttempts: record.OriginAttempts,
		CreatedAt:      record.CreatedAt,
	}
}

// fromAnalyticsNodeAccessLogs 将 analytics 落库模型转回业务模型（含 math 边界保护）。
func fromAnalyticsNodeAccessLogs(rows []analyticsmodel.NodeAccessLog) []*model.OpenFlareAccessLog {
	result := make([]*model.OpenFlareAccessLog, len(rows))
	for index, row := range rows {
		normalizeAccessLogTime(&row)
		var bytesSent int64
		if row.BytesSent <= math.MaxInt64 {
			bytesSent = int64(row.BytesSent)
		} else {
			bytesSent = math.MaxInt64
		}
		var requestLength int64
		if row.RequestLength <= math.MaxInt64 {
			requestLength = int64(row.RequestLength)
		} else {
			requestLength = math.MaxInt64
		}
		result[index] = &model.OpenFlareAccessLog{
			RequestID:           row.RequestID,
			StartedAtUnixUs:     row.StartedAtUnixUs,
			PeerAddr:            row.PeerAddr,
			ClientIPSource:      row.ClientIPSource,
			SiteRouteID:         row.SiteRouteID,
			SiteReleaseSequence: row.SiteReleaseSequence,
			SitePayloadChecksum: row.SitePayloadChecksum,
			DetectionCount:      row.DetectionCount,
			DetectionsTruncated: row.DetectionsTruncated,
			DetailState:         row.DetailState,
			HTTPMethod:          row.HTTPMethod,
			SecurityEvents:      row.SecurityEvents,

			ID:             row.ID,
			NodeID:         row.NodeID,
			LoggedAt:       row.LoggedAt,
			RemoteAddr:     row.RemoteAddr,
			Region:         row.Region,
			Host:           row.Host,
			Path:           row.Path,
			UserAgent:      row.UserAgent,
			WAFAction:      row.WAFAction,
			WAFAudit:       row.WAFAudit,
			CacheStatus:    row.CacheStatus,
			CacheReason:    row.CacheReason,
			OriginFetched:  row.OriginFetched,
			OriginBytes:    row.OriginBytes,
			StatusCode:     int(row.StatusCode),
			BytesSent:      bytesSent,
			RequestLength:  requestLength,
			RequestTimeMs:  int64(row.RequestTimeMs),
			ClientASN:      row.ClientASN,
			TCPRTTUs:       row.TCPRTTUs,
			OriginTCPRTTUs: row.OriginTCPRTTUs,
			ErrorReason:    row.ErrorReason,
			ErrorOrigin:    row.ErrorOrigin,
			OriginAttempts: row.OriginAttempts,
			CreatedAt:      row.CreatedAt,
		}
	}
	return result
}

// Drivers can return the same instant in the process time zone. Preserve
// sub-microsecond history for export validation; only new writes truncate.
func normalizeAccessLogTime(row *analyticsmodel.NodeAccessLog) {
	row.LoggedAt = row.LoggedAt.UTC()
	row.CreatedAt = row.CreatedAt.UTC()
}

// New access and audit events share the precision of PostgreSQL and ClickHouse.
func logTimestamp(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }
