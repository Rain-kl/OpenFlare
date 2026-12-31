// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

// CacheAnalyticsSummary aggregates overall, eligible, and bandwidth cache performance metrics.
type CacheAnalyticsSummary struct {
	TotalRequests            int64   `json:"total_requests"`
	EligibleRequests         int64   `json:"eligible_requests"`
	HitRequests              int64   `json:"hit_requests"`
	LocalHitRequests         int64   `json:"local_hit_requests"`
	MeshHitRequests          int64   `json:"mesh_hit_requests"`
	OriginRequests           int64   `json:"origin_requests"`
	MissRequests             int64   `json:"miss_requests"`
	UncachedEligibleRequests int64   `json:"uncached_eligible_requests"`
	BypassRequests           int64   `json:"bypass_requests"`
	TotalBytes               int64   `json:"total_bytes"`
	HitBytes                 int64   `json:"hit_bytes"`
	OverallHitRate           float64 `json:"overall_hit_rate"`
	EligibleHitRate          float64 `json:"eligible_hit_rate"`
	BandwidthHitRate         float64 `json:"bandwidth_hit_rate"`
	LocalHitShare            float64 `json:"local_hit_share"`
	MeshHitShare             float64 `json:"mesh_hit_share"`
}

// CacheReasonCount reports request counts for each uncached or bypassed reason code.
type CacheReasonCount struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

// CacheOriginResourceRank highlights resources repeatedly fetched from the origin.
type CacheOriginResourceRank struct {
	Host        string `json:"host"`
	Path        string `json:"path"`
	MissCount   int64  `json:"miss_count"`
	OriginBytes int64  `json:"origin_bytes"`
	LastReason  string `json:"last_reason,omitempty"`
}

// CacheAnalyticsReport combines summary metrics, uncached reasons, and repeated origin resources.
type CacheAnalyticsReport struct {
	Summary              CacheAnalyticsSummary     `json:"summary"`
	UncachedReasons      []CacheReasonCount        `json:"uncached_reasons"`
	RepeatedOriginAssets []CacheOriginResourceRank `json:"repeated_origin_assets"`
}
