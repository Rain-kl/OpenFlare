// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

import "time"

// ComputeEdgeAttachment tracks a Compute session on an Edge listener.
type ComputeEdgeAttachment struct {
	ID              uint       `json:"id" gorm:"primaryKey"`
	ComputeNodeID   uint       `json:"compute_node_id" gorm:"uniqueIndex:idx_of_compute_edge_node_edge;not null"`
	EdgeNodeID      uint       `json:"edge_node_id" gorm:"index:idx_of_compute_edge_lease;uniqueIndex:idx_of_compute_edge_node_edge;uniqueIndex:idx_of_compute_edge_service;not null"`
	ServiceName     string     `json:"service_name" gorm:"size:128;uniqueIndex:idx_of_compute_edge_service;not null"`
	Transport       string     `json:"transport" gorm:"size:16;not null;default:'noise'"`
	SessionToken    string     `json:"-" gorm:"size:128;not null;default:''"`
	RTTMs           int64      `json:"rtt_ms" gorm:"not null;default:0"`
	ActiveStreams   int64      `json:"active_streams" gorm:"not null;default:0"`
	ComputeVerified bool       `json:"compute_verified" gorm:"not null;default:false"`
	RelayVerified   bool       `json:"relay_verified" gorm:"not null;default:false"`
	LastError       string     `json:"last_error,omitempty" gorm:"type:text;not null;default:''"`
	LeaseExpiresAt  time.Time  `json:"lease_expires_at" gorm:"index:idx_of_compute_edge_lease;not null"`
	ObservedAt      *time.Time `json:"observed_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// TableName returns the GORM table name.
func (ComputeEdgeAttachment) TableName() string {
	return "of_compute_edge_attachments"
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
