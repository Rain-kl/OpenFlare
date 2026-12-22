// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

// NodeAccessLogBucketAggregate is a folded bucket aggregate row.
type NodeAccessLogBucketAggregate struct {
	BucketEpoch      int64 `gorm:"column:bucket_epoch"`
	RequestCount     int64 `gorm:"column:request_count"`
	SuccessCount     int64 `gorm:"column:success_count"`
	ClientErrorCount int64 `gorm:"column:client_error_count"`
	ServerErrorCount int64 `gorm:"column:server_error_count"`
	Status2xxCount   int64 `gorm:"column:status_2xx_count"`
	Status4xxCount   int64 `gorm:"column:status_4xx_count"`
	Status5xxCount   int64 `gorm:"column:status_5xx_count"`
	UniqueIPCount    int64 `gorm:"column:unique_ip_count"`
	UniqueHostCount  int64 `gorm:"column:unique_host_count"`
	BytesSent        int64 `gorm:"column:bytes_sent"`
	RequestLength    int64 `gorm:"column:request_length"`
}

// NodeAccessLogWAFIPAggregate is a per-IP aggregate row for WAF automatic rules.
type NodeAccessLogWAFIPAggregate struct {
	RemoteAddr       string
	RequestCount     int64
	Status404Count   int64
	ClientErrorCount int64
	ServerErrorCount int64
	IPHostCount      int64
	LastSeenEpoch    int64
	StatusCounts     map[int]int64
}

// NodeAccessLogBucketDimension is a bucket dimension value.
type NodeAccessLogBucketDimension struct {
	BucketEpoch int64  `gorm:"column:bucket_epoch"`
	Value       string `gorm:"column:value"`
}

// NodeAccessLogIPAggregate is an IP aggregate row.
type NodeAccessLogIPAggregate struct {
	RemoteAddr       string `gorm:"column:remote_addr"`
	RequestCount     int64  `gorm:"column:request_count"`
	SuccessCount     int64  `gorm:"column:success_count"`
	ClientErrorCount int64  `gorm:"column:client_error_count"`
	ServerErrorCount int64  `gorm:"column:server_error_count"`
	LastSeenEpoch    int64  `gorm:"column:last_seen_epoch"`
}

// NodeAccessLogIPSummary is an IP summary row.
type NodeAccessLogIPSummary struct {
	RemoteAddr      string  `gorm:"column:remote_addr"`
	Region          string  `gorm:"column:region"`
	TotalRequests   int64   `gorm:"column:total_requests"`
	Success2xxCount int64   `gorm:"column:success_2xx_count"`
	SuccessRatio    float64 `gorm:"column:success_ratio"`
	BytesReceived   int64   `gorm:"column:request_length"`
	BytesSent       int64   `gorm:"column:bytes_sent"`
	// RecentRequests is deprecated (always 0); kept for wire compatibility.
	RecentRequests int64 `gorm:"column:recent_requests"`
	LastSeenEpoch  int64 `gorm:"column:last_seen_epoch"`
}

// NodeAccessLogIPTrend is an IP trend bucket row.
type NodeAccessLogIPTrend struct {
	SecurityHits int64 `gorm:"column:security_hits"`
	BucketEpoch  int64 `gorm:"column:bucket_epoch"`
	RequestCount int64 `gorm:"column:request_count"`
}

// NodeAccessLogPerformanceBucket aggregates per-node access log health and latency sums in one time bucket.
type NodeAccessLogPerformanceBucket struct {
	NodeID            string  `gorm:"column:node_id"`
	BucketEpoch       int64   `gorm:"column:bucket_epoch"`
	RequestCount      int64   `gorm:"column:request_count"`
	Status4xxCount    int64   `gorm:"column:status_4xx_count"`
	Status5xxCount    int64   `gorm:"column:status_5xx_count"`
	LatencySumMs      float64 `gorm:"column:latency_sum_ms"`
	LatencyCount      int64   `gorm:"column:latency_count"`
	TCPRTTUsSum       float64 `gorm:"column:tcp_rtt_us_sum"`
	TCPRTTCount       int64   `gorm:"column:tcp_rtt_count"`
	OriginTCPRTTUsSum float64 `gorm:"column:origin_tcp_rtt_us_sum"`
	OriginTCPRTTCount int64   `gorm:"column:origin_tcp_rtt_count"`
}

// NodeAccessLogLatencyQuantiles holds P95 request duration and edge/origin TCP RTT (all in ms) across the window, per bucket, and per node.
type NodeAccessLogLatencyQuantiles struct {
	Overall           *float64
	ByBucket          map[int64]float64
	ByNode            map[string]float64
	EdgeRTTOverall    *float64
	EdgeRTTByBucket   map[int64]float64
	EdgeRTTByNode     map[string]float64
	OriginRTTOverall  *float64
	OriginRTTByBucket map[int64]float64
	OriginRTTByNode   map[string]float64
}
