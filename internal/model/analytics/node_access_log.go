// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import (
	"fmt"
	"time"
)

const (
	nodeAccessLogTableName     = "of_node_access_logs"
	nodeAccessLogInsertColumns = "id, node_id, logged_at, remote_addr, region, host, path, user_agent, cache_status, status_code, bytes_sent, request_length, request_time_ms, created_at, waf_action, waf_audit, client_asn, tcp_rtt_us, request_id, started_at_unix_us, peer_addr, client_ip_source, site_route_id, site_release_sequence, site_payload_checksum, detection_count, detections_truncated, detail_state, http_method, origin_tcp_rtt_us, error_reason, error_origin, origin_attempts, cache_reason, origin_fetched, origin_bytes"
)

// NodeAccessLog stores OpenFlare edge node access records in ClickHouse.
type NodeAccessLog struct {
	ErrorReason         string                 `json:",omitempty" gorm:"column:error_reason"`
	ErrorOrigin         string                 `json:",omitempty" gorm:"column:error_origin"`
	OriginAttempts      uint32                 `json:",omitempty" gorm:"column:origin_attempts"`
	RequestID           string                 `gorm:"column:request_id"`
	StartedAtUnixUs     int64                  `gorm:"column:started_at_unix_us"`
	PeerAddr            string                 `gorm:"column:peer_addr"`
	ClientIPSource      string                 `gorm:"column:client_ip_source"`
	SiteRouteID         uint64                 `gorm:"column:site_route_id"`
	SiteReleaseSequence int64                  `gorm:"column:site_release_sequence"`
	SitePayloadChecksum string                 `gorm:"column:site_payload_checksum"`
	DetectionCount      int16                  `gorm:"column:detection_count"`
	DetectionsTruncated int16                  `gorm:"column:detections_truncated"`
	PendingDetail       *PendingRequestDetail  `json:"-" gorm:"-"`
	HTTPMethod          string                 `json:",omitempty" gorm:"column:http_method"`
	DetailState         string                 `json:",omitempty" gorm:"column:detail_state"`
	SecurityEvents      []RequestSecurityEvent `gorm:"-"`

	WAFAction      string    `gorm:"column:waf_action"`
	WAFAudit       string    `gorm:"column:waf_audit"`
	ID             uint64    `gorm:"column:id"`
	NodeID         string    `gorm:"column:node_id"`
	LoggedAt       time.Time `gorm:"column:logged_at"`
	RemoteAddr     string    `gorm:"column:remote_addr"`
	Region         string    `gorm:"column:region"`
	Host           string    `gorm:"column:host"`
	Path           string    `gorm:"column:path"`
	UserAgent      string    `gorm:"column:user_agent"`
	CacheStatus    string    `gorm:"column:cache_status"`
	OriginFetched  bool      `json:"origin_fetched,omitempty" gorm:"column:origin_fetched"`
	OriginBytes    uint64    `json:"origin_bytes,omitempty" gorm:"column:origin_bytes"`
	CacheReason    string    `json:",omitempty" gorm:"column:cache_reason"`
	StatusCode     int32     `gorm:"column:status_code"`
	BytesSent      uint64    `gorm:"column:bytes_sent"`
	RequestLength  uint64    `gorm:"column:request_length"`
	RequestTimeMs  uint32    `gorm:"column:request_time_ms"`
	ClientASN      uint32    `gorm:"column:client_asn"`
	TCPRTTUs       uint32    `gorm:"column:tcp_rtt_us"`
	OriginTCPRTTUs uint32    `gorm:"column:origin_tcp_rtt_us"`
	CreatedAt      time.Time `gorm:"column:created_at"`
}

// ValidHTTPMethod allows only the bounded request log vocabulary.
func ValidHTTPMethod(method string) bool {
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE", "OTHER":
		return true
	}
	return false
}

// TableName returns the ClickHouse table name.
func (NodeAccessLog) TableName() string {
	return nodeAccessLogTableName
}

// InsertColumns returns comma-separated column names for batch insert.
func (NodeAccessLog) InsertColumns() string {
	return nodeAccessLogInsertColumns
}

// BatchInsertSQL returns the INSERT prefix used by native batch writers.
func (NodeAccessLog) BatchInsertSQL() string {
	return fmt.Sprintf("INSERT INTO %s (%s)", nodeAccessLogTableName, nodeAccessLogInsertColumns)
}
