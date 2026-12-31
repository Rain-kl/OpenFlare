// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"math"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

const (
	cacheAnalyticsPercentScale = 100.0
	cacheAnalyticsRoundScale   = 100.0
	defaultCacheAnalyticsLimit = 20
	maxCacheAnalyticsLimit     = 100
	cacheHitStatusSQL          = "('HIT','HIT_MESH','STALE','UPDATING','REVALIDATED')"
	cacheLocalHitSQL           = "(cache_status IN ('HIT','STALE','UPDATING') AND NOT origin_fetched)"
	cacheMissSQL               = "(cache_status IN ('MISS','EXPIRED','REVALIDATED') OR (cache_status IN ('STALE','UPDATING') AND origin_fetched))"
	cacheBypassStatus          = "BYPASS"
	cacheMeshHitStatus         = "HIT_MESH"
	cacheEligibleUnstoredSQL   = "(origin_fetched AND cache_status = '-' AND cache_reason IN ('shared_cache_not_declared','no_freshness'))"
	cacheHTTPOnlySQL           = "cache_status NOT IN ('PAGES_HIT','PAGES_MESH','PAGES_MISS')"
)

func normalizeCacheAnalyticsLimit(limit int) int {
	if limit <= 0 {
		return defaultCacheAnalyticsLimit
	}
	if limit > maxCacheAnalyticsLimit {
		return maxCacheAnalyticsLimit
	}
	return limit
}

func ratioPercent(part, total int64) float64 {
	if total <= 0 || part <= 0 {
		return 0
	}
	pct := float64(part) * cacheAnalyticsPercentScale / float64(total)
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	return math.Round(pct*cacheAnalyticsRoundScale) / cacheAnalyticsRoundScale
}

func finalizeCacheAnalyticsReport(
	summary analyticsmodel.CacheAnalyticsSummary,
	reasons []analyticsmodel.CacheReasonCount,
	assets []analyticsmodel.CacheOriginResourceRank,
) analyticsmodel.CacheAnalyticsReport {
	summary.HitRequests = summary.LocalHitRequests + summary.MeshHitRequests
	summary.EligibleRequests = summary.HitRequests + summary.MissRequests + summary.UncachedEligibleRequests
	summary.OverallHitRate = ratioPercent(summary.HitRequests, summary.TotalRequests)
	summary.EligibleHitRate = ratioPercent(summary.HitRequests, summary.EligibleRequests)
	summary.BandwidthHitRate = ratioPercent(summary.HitBytes, summary.TotalBytes)
	summary.LocalHitShare = ratioPercent(summary.LocalHitRequests, summary.HitRequests)
	summary.MeshHitShare = ratioPercent(summary.MeshHitRequests, summary.HitRequests)
	if reasons == nil {
		reasons = []analyticsmodel.CacheReasonCount{}
	}
	if assets == nil {
		assets = []analyticsmodel.CacheOriginResourceRank{}
	}
	return analyticsmodel.CacheAnalyticsReport{
		Summary:              summary,
		UncachedReasons:      reasons,
		RepeatedOriginAssets: assets,
	}
}
