// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package model

import (
	"net/netip"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// OpenFlareMetricSnapshot stores a Komari-aligned node performance snapshot in logstore (table: of_node_metric_snapshots).
// DDL is managed by goose across PostgreSQL, SQLite, and ClickHouse; reads/writes go through internal/repository/logstore.
type OpenFlareMetricSnapshot struct {
	ID                uint      `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	NodeID            string    `json:"node_id" gorm:"column:node_id;index;size:64;not null"`
	CapturedAt        time.Time `json:"captured_at" gorm:"column:captured_at;index"`
	CPUUsagePercent   float64   `json:"cpu_usage_percent" gorm:"column:cpu"`
	GPUUsagePercent   float64   `json:"gpu_usage_percent" gorm:"column:gpu"`
	MemoryUsedBytes   int64     `json:"memory_used_bytes" gorm:"column:ram"`
	MemoryTotalBytes  int64     `json:"memory_total_bytes" gorm:"column:ram_total"`
	SwapUsedBytes     int64     `json:"swap_used_bytes" gorm:"column:swap"`
	SwapTotalBytes    int64     `json:"swap_total_bytes" gorm:"column:swap_total"`
	Load1             float64   `json:"load1" gorm:"column:load"`
	Load5             float64   `json:"load5" gorm:"column:load5"`
	Load15            float64   `json:"load15" gorm:"column:load15"`
	Temp              float64   `json:"temp" gorm:"column:temp"`
	StorageUsedBytes  int64     `json:"storage_used_bytes" gorm:"column:disk"`
	StorageTotalBytes int64     `json:"storage_total_bytes" gorm:"column:disk_total"`
	DiskReadBytes     int64     `json:"disk_read_bytes" gorm:"column:disk_read_bytes"`
	DiskWriteBytes    int64     `json:"disk_write_bytes" gorm:"column:disk_write_bytes"`
	NetIn             int64     `json:"net_in" gorm:"column:net_in"`
	NetOut            int64     `json:"net_out" gorm:"column:net_out"`
	NetworkRxBytes    int64     `json:"network_rx_bytes" gorm:"column:net_total_down"`
	NetworkTxBytes    int64     `json:"network_tx_bytes" gorm:"column:net_total_up"`
	ProcessCount      int       `json:"process_count" gorm:"column:process"`
	TCPConnections    int       `json:"tcp_connections" gorm:"column:connections"`
	UDPConnections    int       `json:"udp_connections" gorm:"column:connections_udp"`
	UptimeSeconds     int64     `json:"uptime_seconds" gorm:"column:uptime"`
	CreatedAt         time.Time `json:"created_at" gorm:"column:created_at;autoCreateTime"`
}

// TableName returns the GORM table name.
func (OpenFlareMetricSnapshot) TableName() string {
	return "of_node_metric_snapshots"
}

// OpenFlareAccessLog stores a single access log row in ClickHouse (database: openflare, table: of_node_access_logs).
// ClickHouse DDL is managed by goose; reads/writes go through internal/repository/logstore.
type OpenFlareAccessLog struct {
	ErrorReason         string                           `json:"-" gorm:"column:error_reason"`
	ErrorOrigin         string                           `json:"-" gorm:"column:error_origin"`
	OriginAttempts      uint32                           `json:"-" gorm:"column:origin_attempts"`
	RequestID           string                           `json:"-" gorm:"column:request_id"`
	StartedAtUnixUs     int64                            `json:"-" gorm:"column:started_at_unix_us"`
	PeerAddr            string                           `json:"-" gorm:"column:peer_addr"`
	ClientIPSource      string                           `json:"-" gorm:"column:client_ip_source"`
	SiteRouteID         uint64                           `json:"-" gorm:"column:site_route_id"`
	SiteReleaseSequence int64                            `json:"-" gorm:"column:site_release_sequence"`
	SitePayloadChecksum string                           `json:"-" gorm:"column:site_payload_checksum"`
	DetectionCount      int16                            `json:"-" gorm:"column:detection_count"`
	DetectionsTruncated int16                            `json:"-" gorm:"column:detections_truncated"`
	PendingDetail       *analytics.PendingRequestDetail  `json:"-" gorm:"-"`
	HTTPMethod          string                           `json:"-" gorm:"column:http_method"`
	DetailState         string                           `json:"-" gorm:"column:detail_state"`
	SecurityEvents      []analytics.RequestSecurityEvent `json:"-" gorm:"-"`

	WAFAction      string    `json:"-" gorm:"column:waf_action"`
	WAFAudit       string    `json:"-" gorm:"column:waf_audit"`
	ID             uint64    `json:"id,string" gorm:"column:id"`
	NodeID         string    `json:"node_id" gorm:"index;size:64;not null"`
	LoggedAt       time.Time `json:"logged_at" gorm:"index"`
	RemoteAddr     string    `json:"remote_addr" gorm:"index;size:128"`
	Region         string    `json:"region" gorm:"size:128"`
	Host           string    `json:"host" gorm:"index;size:255"`
	Path           string    `json:"path" gorm:"size:2048"`
	UserAgent      string    `json:"user_agent" gorm:"column:user_agent;size:512"`
	CacheStatus    string    `json:"cache_status" gorm:"column:cache_status;size:32"`
	OriginFetched  bool      `json:"origin_fetched,omitempty" gorm:"column:origin_fetched"`
	OriginBytes    uint64    `json:"origin_bytes,omitempty" gorm:"column:origin_bytes"`
	CacheReason    string    `json:"cache_reason,omitempty" gorm:"column:cache_reason;size:32"`
	StatusCode     int       `json:"status_code" gorm:"index"`
	BytesSent      int64     `json:"bytes_sent" gorm:"column:bytes_sent;not null;default:0"`
	RequestLength  int64     `json:"request_length" gorm:"column:request_length;not null;default:0"`
	RequestTimeMs  int64     `json:"request_time_ms" gorm:"column:request_time_ms;not null;default:0"`
	ClientASN      uint32    `json:"client_asn" gorm:"column:client_asn;not null;default:0"`
	TCPRTTUs       uint32    `json:"tcp_rtt_us" gorm:"column:tcp_rtt_us;not null;default:0"`
	OriginTCPRTTUs uint32    `json:"origin_tcp_rtt_us" gorm:"column:origin_tcp_rtt_us;not null;default:0"`
	CreatedAt      time.Time `json:"created_at" gorm:"autoCreateTime"`
}

// TableName returns the GORM table name.
func (OpenFlareAccessLog) TableName() string {
	return "of_node_access_logs"
}

// OpenFlareAccessLogRegionCount aggregates access log regions and latency.
type OpenFlareAccessLogRegionCount struct {
	Region           string  `json:"region"`
	Count            int64   `json:"count"`
	AvgRequestTimeMs float64 `json:"avg_request_time_ms"`
	AvgTCPRTTMs      float64 `json:"avg_tcp_rtt_ms"`
}

// OpenFlareHealthEvent stores node health alert events.
type OpenFlareHealthEvent struct {
	ID               uint       `json:"id" gorm:"primaryKey;autoIncrement"`
	NodeID           string     `json:"node_id" gorm:"index;size:64;not null"`
	EventType        string     `json:"event_type" gorm:"index;size:64;not null"`
	Severity         string     `json:"severity" gorm:"size:16;not null"`
	Status           string     `json:"status" gorm:"index;size:16;not null"`
	Message          string     `json:"message" gorm:"type:text"`
	FirstTriggeredAt time.Time  `json:"first_triggered_at" gorm:"index"`
	LastTriggeredAt  time.Time  `json:"last_triggered_at" gorm:"index"`
	ReportedAt       time.Time  `json:"reported_at" gorm:"index"`
	ResolvedAt       *time.Time `json:"resolved_at" gorm:"index"`
	MetadataJSON     string     `json:"metadata_json" gorm:"type:text"`
	CreatedAt        time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt        time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the GORM table name.
func (OpenFlareHealthEvent) TableName() string {
	return "of_node_health_events"
}

// OpenFlareAccessLogQuery filters access log list queries.
type OpenFlareAccessLogQuery struct {
	// RemoteAddrRange intersects all other filters; nil preserves prior matching semantics.
	RemoteAddrRange    *netip.Prefix `json:"-"`
	ExactHost          string
	SiteRouteID        *uint64
	HTTPMethod         string
	DetailState        string
	DetailLiveAtUnixUs int64
	MatchedRuleID      uint32

	RequestID       string
	ID              uint64
	WAFAction       string
	ExactRemoteAddr bool
	NodeID          string
	RemoteAddr      string
	Host            string
	// Hosts matches case-insensitively and takes precedence over Host.
	// Exact names match only that host; *.example.com matches one or more
	// nonempty subdomain levels, excluding example.com itself.
	Hosts []string
	Path  string
	// StatusCode filters by exact HTTP status code when > 0.
	StatusCode int
	// StatusClass filters by HTTP status class 1..5 (e.g. 5 matches 500..599) when in [1, 5].
	StatusClass int
	Since       time.Time
	Until       time.Time
	Page        int
	PageSize    int
	SortBy      string
	SortOrder   string
}

// OpenFlareAccessLogBucketQuery filters folded access log queries (v1 stub).
type OpenFlareAccessLogBucketQuery struct {
	NodeID     string
	RemoteAddr string
	Host       string
	// Hosts follows OpenFlareAccessLogQuery.Hosts exact and wildcard matching.
	Hosts       []string
	Path        string
	Since       time.Time
	Until       time.Time
	Page        int
	PageSize    int
	SortBy      string
	SortOrder   string
	FoldMinutes int
}

// OpenFlareAccessLogBucketRow is a folded access log bucket row (v1 stub).
type OpenFlareAccessLogBucketRow struct {
	BucketEpoch      int64 `json:"bucket_epoch"`
	RequestCount     int64 `json:"request_count"`
	UniqueIPCount    int64 `json:"unique_ip_count"`
	UniqueHostCount  int64 `json:"unique_host_count"`
	SuccessCount     int64 `json:"success_count"`
	ClientErrorCount int64 `json:"client_error_count"`
	ServerErrorCount int64 `json:"server_error_count"`
	Status2xxCount   int64 `json:"status_2xx_count"`
	Status4xxCount   int64 `json:"status_4xx_count"`
	Status5xxCount   int64 `json:"status_5xx_count"`
	BytesSent        int64 `json:"bytes_sent"`
	RequestLength    int64 `json:"request_length"`
}

// OpenFlareAccessLogBucketIPQuery filters folded IP summary queries (v1 stub).
type OpenFlareAccessLogBucketIPQuery struct {
	NodeID          string
	RemoteAddr      string
	Host            string
	Path            string
	BucketStartedAt time.Time
	FoldMinutes     int
	Page            int
	PageSize        int
	SortBy          string
	SortOrder       string
}

// OpenFlareAccessLogBucketIPRow is a folded IP row (v1 stub).
type OpenFlareAccessLogBucketIPRow struct {
	RemoteAddr       string `json:"remote_addr"`
	RequestCount     int64  `json:"request_count"`
	SuccessCount     int64  `json:"success_count"`
	ClientErrorCount int64  `json:"client_error_count"`
	ServerErrorCount int64  `json:"server_error_count"`
	LastSeenEpoch    int64  `json:"last_seen_epoch"`
}

// OpenFlareAccessLogIPSummaryQuery filters IP summary list queries (v1 stub).
type OpenFlareAccessLogIPSummaryQuery struct {
	NodeID     string
	RemoteAddr string
	Host       string
	Since      time.Time
	Until      time.Time
	Page       int
	PageSize   int
	SortBy     string
	SortOrder  string
}

// OpenFlareAccessLogIPSummaryRow is an IP summary row (v1 stub).
type OpenFlareAccessLogIPSummaryRow struct {
	RemoteAddr      string  `json:"remote_addr"`
	Region          string  `json:"region"`
	TotalRequests   int64   `json:"total_requests"`
	Success2xxCount int64   `json:"success_2xx_count"`
	SuccessRatio    float64 `json:"success_ratio"`
	BytesReceived   int64   `json:"bytes_received"`
	BytesSent       int64   `json:"bytes_sent"`
	// RecentRequests is deprecated and always 0.
	RecentRequests int64 `json:"recent_requests"`
	LastSeenEpoch  int64 `json:"last_seen_epoch"`
}

// OpenFlareAccessLogIPTrendQuery filters IP trend queries (v1 stub).
type OpenFlareAccessLogIPTrendQuery struct {
	NodeID        string
	RemoteAddr    string
	Host          string
	Since         time.Time
	BucketMinutes int
}

// OpenFlareAccessLogIPTrendRow is an IP trend bucket row (v1 stub).
type OpenFlareAccessLogIPTrendRow struct {
	BucketEpoch  int64 `json:"bucket_epoch"`
	RequestCount int64 `json:"request_count"`
}

// OpenFlareAccessLogWAFIPAggregate is a per-IP aggregate row for WAF automatic rules.
type OpenFlareAccessLogWAFIPAggregate struct {
	RemoteAddr       string
	RequestCount     int
	Status404Count   int
	ClientErrorCount int
	ServerErrorCount int
	IPHostCount      int
	LastSeenEpoch    int64
	StatusCounts     map[int]int
}

// OpenFlareTrafficHourly is an hourly traffic rollup row.
type OpenFlareTrafficHourly struct {
	NodeID             string    `json:"node_id"`
	Hour               time.Time `json:"hour"`
	RequestCount       int64     `json:"request_count"`
	ErrorCount         int64     `json:"error_count"`
	UniqueVisitorCount int64     `json:"unique_visitor_count"`
}

// OpenFlareAccessLogHourly is a per-node/host hourly access log rollup.
type OpenFlareAccessLogHourly struct {
	NodeID        string    `json:"node_id"`
	Hour          time.Time `json:"hour"`
	Host          string    `json:"host"`
	RequestCount  int64     `json:"request_count"`
	ErrorCount    int64     `json:"error_count"`
	BytesSent     int64     `json:"bytes_sent"`
	RequestLength int64     `json:"request_length"`
}

// OpenFlareMetricHourly is an hourly metric snapshot aggregation row.
type OpenFlareMetricHourly struct {
	Hour                      time.Time `json:"hour"`
	AverageCPUUsagePercent    float64   `json:"average_cpu_usage_percent"`
	AverageMemoryUsagePercent float64   `json:"average_memory_usage_percent"`
	NetworkRxBytes            int64     `json:"network_rx_bytes"`
	NetworkTxBytes            int64     `json:"network_tx_bytes"`
	DiskReadBytes             int64     `json:"disk_read_bytes"`
	DiskWriteBytes            int64     `json:"disk_write_bytes"`
	ReportedNodes             int       `json:"reported_nodes"`
}
