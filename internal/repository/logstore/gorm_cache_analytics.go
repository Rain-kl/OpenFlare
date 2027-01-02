// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *gormLogStore) CacheAnalytics(ctx context.Context, query model.OpenFlareAccessLogQuery, limit int) (analyticsmodel.CacheAnalyticsReport, error) {
	f := toNodeAccessLogFilter(query)
	rowLimit := normalizeCacheAnalyticsLimit(limit)

	var summary analyticsmodel.CacheAnalyticsSummary
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).Where(cacheHTTPOnlySQL)
	err := q.Select(
		"COUNT(*) AS total_requests, "+
			"COALESCE(SUM(CASE WHEN origin_fetched THEN 1 ELSE 0 END), 0) AS origin_requests, "+
			"COALESCE(SUM(CASE WHEN "+cacheLocalHitSQL+" THEN 1 ELSE 0 END), 0) AS local_hit_requests, "+
			"COALESCE(SUM(CASE WHEN cache_status = ? THEN 1 ELSE 0 END), 0) AS mesh_hit_requests, "+
			"COALESCE(SUM(CASE WHEN "+cacheMissSQL+" THEN 1 ELSE 0 END), 0) AS miss_requests, "+
			"COALESCE(SUM(CASE WHEN "+cacheEligibleUnstoredSQL+" THEN 1 ELSE 0 END), 0) AS uncached_eligible_requests, "+
			"COALESCE(SUM(CASE WHEN cache_status = ? THEN 1 ELSE 0 END), 0) AS bypass_requests, "+
			"COALESCE(SUM(bytes_sent), 0) AS total_bytes, "+
			"COALESCE(SUM(CASE WHEN cache_status IN "+cacheHitStatusSQL+" THEN bytes_sent ELSE 0 END), 0) AS hit_bytes",
		cacheMeshHitStatus,
		cacheBypassStatus,
	).Scan(&summary).Error
	if err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, err
	}

	var reasons []analyticsmodel.CacheReasonCount
	reasonsQ := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).Where(cacheHTTPOnlySQL).
		Select("cache_reason AS reason, COUNT(*) AS count").
		Where("trim(cache_reason) <> ''").
		Group("cache_reason").
		Order("count DESC, cache_reason ASC").
		Limit(rowLimit)
	if err := reasonsQ.Scan(&reasons).Error; err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, err
	}

	var assets []analyticsmodel.CacheOriginResourceRank
	// Ordinary misses have no cache_reason; rank non-empty reasons first to report the latest recorded one.
	ranked := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).
		Where(cacheHTTPOnlySQL).
		Where("origin_fetched AND trim(host) <> '' AND trim(path) <> ''").
		Select("host, path, origin_bytes, cache_reason, ROW_NUMBER() OVER (PARTITION BY host, path ORDER BY CASE WHEN trim(cache_reason) <> '' THEN 0 ELSE 1 END, logged_at DESC, id DESC) AS reason_rank")
	assetsQ := s.db.WithContext(ctx).Table("(?) AS ranked", ranked).
		Select("host, path, COUNT(*) AS miss_count, SUM(origin_bytes) AS origin_bytes, MAX(CASE WHEN reason_rank = 1 THEN cache_reason END) AS last_reason").
		Group("host, path").Having("COUNT(*) > 1").
		Order("miss_count DESC, origin_bytes DESC, host ASC, path ASC").
		Limit(rowLimit)
	if err := assetsQ.Scan(&assets).Error; err != nil {
		return analyticsmodel.CacheAnalyticsReport{}, err
	}

	return finalizeCacheAnalyticsReport(summary, reasons, assets), nil
}
