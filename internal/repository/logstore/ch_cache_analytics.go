// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) CacheAnalytics(ctx context.Context, query model.OpenFlareAccessLogQuery, limit int) (analyticsmodel.CacheAnalyticsReport, error) {
	conn, err := chConn()
	if err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, err
	}
	rowLimit := normalizeCacheAnalyticsLimit(limit)
	clause, args := buildCHNodeAccessLogFilterClause(toNodeAccessLogFilter(query))
	clause = "(" + clause + ") AND " + cacheHTTPOnlySQL
	table := analyticsmodel.NodeAccessLog{}.TableName()

	summarySQL := fmt.Sprintf(`
SELECT
	count() AS total_requests,
	countIf(origin_fetched) AS origin_requests,
	countIf(%s) AS local_hit_requests,
	countIf(cache_status = '%s') AS mesh_hit_requests,
	countIf(%s) AS miss_requests,
	countIf(%s) AS uncached_eligible_requests,
	countIf(cache_status = '%s') AS bypass_requests,
	sum(bytes_sent) AS total_bytes,
	sumIf(bytes_sent, cache_status IN %s) AS hit_bytes
FROM %s
WHERE %s`,
		cacheLocalHitSQL,
		cacheMeshHitStatus,
		cacheMissSQL,
		cacheEligibleUnstoredSQL,
		cacheBypassStatus,
		cacheHitStatusSQL,
		table,
		clause,
	)
	var totalReqs, originRequests, localHits, meshHits, misses, uncachedEligible, bypasses, totalBytes, hitBytes uint64
	if err := conn.QueryRow(ctx, summarySQL, args...).Scan(
		&totalReqs, &originRequests, &localHits, &meshHits, &misses, &uncachedEligible, &bypasses, &totalBytes, &hitBytes,
	); err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, fmt.Errorf("cache analytics summary: %w", err)
	}
	summary := analyticsmodel.CacheAnalyticsSummary{
		TotalRequests:            safeInt64Count(totalReqs),
		OriginRequests:           safeInt64Count(originRequests),
		LocalHitRequests:         safeInt64Count(localHits),
		MeshHitRequests:          safeInt64Count(meshHits),
		MissRequests:             safeInt64Count(misses),
		UncachedEligibleRequests: safeInt64Count(uncachedEligible),
		BypassRequests:           safeInt64Count(bypasses),
		TotalBytes:               safeInt64Count(totalBytes),
		HitBytes:                 safeInt64Count(hitBytes),
	}

	reasonsSQL := fmt.Sprintf(`
SELECT cache_reason AS reason, count() AS count
FROM %s
WHERE %s AND trim(cache_reason) != ''
GROUP BY cache_reason
ORDER BY count DESC, cache_reason ASC%s`, table, clause, clickHouseLimitClause)
	reasonArgs := append(append([]any{}, args...), rowLimit)
	reasonRows, err := conn.Query(ctx, reasonsSQL, reasonArgs...)
	if err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, fmt.Errorf("cache analytics reasons: %w", err)
	}
	defer func() { _ = reasonRows.Close() }()
	var reasons []analyticsmodel.CacheReasonCount
	for reasonRows.Next() {
		var reason string
		var count uint64
		if err := reasonRows.Scan(&reason, &count); err != nil {
			return analyticsmodel.CacheAnalyticsReport{}, fmt.Errorf("scan cache reason row: %w", err)
		}
		reasons = append(reasons, analyticsmodel.CacheReasonCount{Reason: reason, Count: safeInt64Count(count)})
	}
	if err := reasonRows.Err(); err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, fmt.Errorf("iterate cache reason rows: %w", err)
	}

	assetsSQL := fmt.Sprintf(`
SELECT host, path, count() AS miss_count, sum(origin_bytes) AS fetched_bytes, argMaxIf(cache_reason, tuple(logged_at, id), trim(cache_reason) != '') AS last_reason
FROM %s
WHERE %s AND origin_fetched AND trim(host) != '' AND trim(path) != ''
GROUP BY host, path
HAVING count() > 1
ORDER BY miss_count DESC, fetched_bytes DESC, host ASC, path ASC%s`, table, clause, clickHouseLimitClause)
	assetArgs := append(append([]any{}, args...), rowLimit)
	assetRows, err := conn.Query(ctx, assetsSQL, assetArgs...)
	if err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, fmt.Errorf("cache analytics origin assets: %w", err)
	}
	defer func() { _ = assetRows.Close() }()
	var assets []analyticsmodel.CacheOriginResourceRank
	for assetRows.Next() {
		var (
			host, path, lastReason string
			missCount, originBytes uint64
		)
		if err := assetRows.Scan(&host, &path, &missCount, &originBytes, &lastReason); err != nil {
			return analyticsmodel.CacheAnalyticsReport{}, fmt.Errorf("scan cache origin asset row: %w", err)
		}
		assets = append(assets, analyticsmodel.CacheOriginResourceRank{
			Host:        host,
			Path:        path,
			MissCount:   safeInt64Count(missCount),
			OriginBytes: safeInt64Count(originBytes),
			LastReason:  lastReason,
		})
	}
	if err := assetRows.Err(); err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, fmt.Errorf("iterate cache origin asset rows: %w", err)
	}

	return finalizeCacheAnalyticsReport(summary, reasons, assets), nil
}
