// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package model

import (
	"net/http"
	"strings"
	"time"
)

// ComputeConnectionMode limits which path type an instance can use.
type ComputeConnectionMode string

// AllowsPath preserves local and direct routing on existing instances. Relay requires a selected pool.
func (mode ComputeConnectionMode) AllowsPath(kind string) bool {
	if mode == "" {
		return kind == ComputePathKindLocalUnix || kind == ComputePathKindDirect
	}
	return string(mode) == kind
}

// Compute path selection priorities, diagnostic codes, outcomes, and relay observation windows.
const (
	// ComputePathKindLocalUnix connects an Edge node to a colocated Compute executor via Unix domain socket.
	ComputePathKindLocalUnix = "local_unix"
	// ComputePathKindDirect connects an Edge node directly to a Compute executor's public HTTPS endpoint.
	ComputePathKindDirect = "direct"
	// ComputePathKindRelay connects an Edge node to a Compute executor via a Relay Noise attachment.
	ComputePathKindRelay = "relay"
	// ComputePathKindEdgeMesh reaches a colocated executor through an authorized Edge QUIC path.
	ComputePathKindEdgeMesh = "ofc"
	// ComputePathKindEdgeIngress reaches a Compute instance attached to the local Edge listener.
	ComputePathKindEdgeIngress = "edge_ingress"

	ComputePathPriorityLocalUnix   = 1
	ComputePathPriorityDirect      = 2
	ComputePathPriorityRelay       = 3
	ComputePathPriorityEdgeIngress = 3
	computePathPriorityUnknown     = 99

	ComputeDiagnosticOK               = "ok"
	ComputeDiagnosticNoCandidatePaths = "no_candidate_paths"
	ComputeDiagnosticConnectionFailed = "connection_failed"
	ComputeDiagnosticAuthFailed       = "auth_failed"
	ComputeDiagnosticExecutorNotReady = "executor_not_ready"

	ComputeOutcomeConnected           = "connected"
	ComputeOutcomeRejected            = "rejected"
	ComputeOutcomeExecutorNotReady    = "executor_not_ready"
	ComputeOutcomeUpstreamUnavailable = "upstream_unavailable"
	ComputeOutcomeUnexpectedReply     = "unexpected_reply"
	ComputeOutcomeTimeout             = "timeout"
	ComputeOutcomeUnreachable         = "unreachable"
	ComputeOutcomeInvalidPath         = "invalid_path"
	ComputeOutcomeExpired             = "expired"

	ComputeRelayServicePrefix     = "compute_node_"
	ComputeObservationFreshWindow = 90 * time.Second
	ComputeObservationStaleWindow = 10 * time.Minute
)

// ComputeRelayAttachment tracks a direct Compute-to-Relay Rathole Noise session lease.
type ComputeRelayAttachment struct {
	ID              uint       `json:"id" gorm:"primaryKey"`
	ComputeNodeID   uint       `json:"compute_node_id" gorm:"uniqueIndex:idx_of_compute_relay_node_relay;not null"`
	RelayID         uint       `json:"relay_id" gorm:"index:idx_of_compute_relay_relay;uniqueIndex:idx_of_compute_relay_node_relay;uniqueIndex:idx_of_compute_relay_service;not null"`
	ServiceName     string     `json:"service_name" gorm:"size:128;uniqueIndex:idx_of_compute_relay_service;not null"`
	Transport       string     `json:"transport" gorm:"size:16;not null;default:'noise'"`
	SessionToken    string     `json:"-" gorm:"size:128;not null;default:''"`
	RTTMs           int64      `json:"rtt_ms" gorm:"not null;default:0"`
	ActiveStreams   int64      `json:"active_streams" gorm:"not null;default:0"`
	ComputeVerified bool       `json:"compute_verified" gorm:"not null;default:false"`
	RelayVerified   bool       `json:"relay_verified" gorm:"not null;default:false"`
	LastError       string     `json:"last_error,omitempty" gorm:"type:text;not null;default:''"`
	LeaseExpiresAt  time.Time  `json:"lease_expires_at" gorm:"index:idx_of_compute_relay_relay;not null"`
	ObservedAt      *time.Time `json:"observed_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// TableName returns the GORM table name.
func (ComputeRelayAttachment) TableName() string {
	return "of_compute_relay_attachments"
}

// ComputePathObservation persists a real Edge-to-Compute path probe or live call observation.
type ComputePathObservation struct {
	ID             uint      `json:"id" gorm:"primaryKey"`
	EdgeNodeID     uint      `json:"edge_node_id" gorm:"uniqueIndex:idx_of_compute_obs_key;index:idx_of_compute_obs_edge;not null"`
	ComputeNodeID  uint      `json:"compute_node_id" gorm:"uniqueIndex:idx_of_compute_obs_key;index:idx_of_compute_obs_compute;not null"`
	PathKind       string    `json:"path_kind" gorm:"size:16;uniqueIndex:idx_of_compute_obs_key;not null"`
	RelayID        uint      `json:"relay_id" gorm:"uniqueIndex:idx_of_compute_obs_key;not null;default:0"`
	Source         string    `json:"source" gorm:"size:16;not null;default:'probe'"`
	Outcome        string    `json:"outcome" gorm:"size:32;not null"`
	DiagnosticCode string    `json:"diagnostic_code" gorm:"size:32;not null"`
	RTTMs          float64   `json:"rtt_ms" gorm:"not null;default:0"`
	HTTPCode       int       `json:"http_code" gorm:"not null;default:0"`
	Detail         string    `json:"detail,omitempty" gorm:"type:text;not null;default:''"`
	ObservedAt     time.Time `json:"observed_at" gorm:"index:idx_of_compute_obs_compute;index:idx_of_compute_obs_edge;not null"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// TableName returns the GORM table name.
func (ComputePathObservation) TableName() string {
	return "of_compute_path_observations"
}

// ComputePathPriority returns the canonical routing priority (smaller is higher priority).
func ComputePathPriority(kind string) int {
	switch strings.TrimSpace(kind) {
	case ComputePathKindLocalUnix:
		return ComputePathPriorityLocalUnix
	case ComputePathKindDirect:
		return ComputePathPriorityDirect
	case ComputePathKindRelay:
		return ComputePathPriorityRelay
	default:
		return computePathPriorityUnknown
	}
}

// ClassifyComputeDiagnosticCode maps a raw probe/call outcome and HTTP status to one of the canonical diagnostic states.
func ClassifyComputeDiagnosticCode(outcome string, httpCode int) string {
	switch strings.TrimSpace(outcome) {
	case ComputeOutcomeConnected:
		return ComputeDiagnosticOK
	case ComputeOutcomeRejected, ComputeOutcomeExpired:
		return ComputeDiagnosticAuthFailed
	case ComputeOutcomeExecutorNotReady:
		return ComputeDiagnosticExecutorNotReady
	case ComputeOutcomeUpstreamUnavailable:
		if httpCode == http.StatusServiceUnavailable {
			return ComputeDiagnosticExecutorNotReady
		}
		return ComputeDiagnosticConnectionFailed
	case ComputeOutcomeTimeout, ComputeOutcomeUnreachable, ComputeOutcomeInvalidPath, ComputeOutcomeUnexpectedReply:
		return ComputeDiagnosticConnectionFailed
	default:
		switch httpCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return ComputeDiagnosticAuthFailed
		case http.StatusServiceUnavailable:
			return ComputeDiagnosticExecutorNotReady
		default:
			return ComputeDiagnosticConnectionFailed
		}
	}
}
