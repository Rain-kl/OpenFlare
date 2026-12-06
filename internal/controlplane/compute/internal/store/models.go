// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store isolates Compute persistence and GORM models inside internal/controlplane/compute.
package store

import (
	"errors"
	"time"
)

const (
	sqliteDialect     = "sqlite"
	colRetireAt       = "retire_at"
	colReadyUntil     = "ready_until"
	colServing        = "serving"
	colReportSequence = "report_sequence"
)

var (
	// ErrNotFound indicates the requested compute resource was not found.
	ErrNotFound = errors.New("compute resource not found")
	// ErrIntentChanged indicates the supplied release revision or target is stale.
	ErrIntentChanged = errors.New("compute intent changed")
	// ErrAttemptChanged indicates the executor attempt has been fenced.
	ErrAttemptChanged = errors.New("compute preparation attempt changed")
	// ErrReportSuperseded indicates a newer readiness report already arrived.
	ErrReportSuperseded = errors.New("compute readiness report superseded")
	// ErrRuntimeState indicates that the project cannot perform the requested lifecycle action.
	ErrRuntimeState = errors.New("compute runtime action is unavailable")
)

// ProjectRow maps directly to of_compute_projects.
type ProjectRow struct {
	ID                uint        `gorm:"primaryKey"`
	OwnerUserID       uint64      `gorm:"not null;default:0;index:idx_of_compute_projects_owner"`
	Name              string      `gorm:"column:name"`
	IntentRevision    uint64      `gorm:"column:intent_revision"`
	Stopped           bool        `gorm:"not null;default:false"`
	RuntimeGeneration uint64      `gorm:"not null;default:0"`
	CreatedAt         time.Time   `gorm:"column:created_at"`
	UpdatedAt         time.Time   `gorm:"column:updated_at"`
	Targets           []TargetRow `gorm:"-"`
}

// TableName returns the database table name.
func (ProjectRow) TableName() string { return "of_compute_projects" }

// TargetRow maps directly to of_compute_targets.
type TargetRow struct {
	ProjectID     uint            `gorm:"primaryKey;autoIncrement:false"`
	RegionID      uint            `gorm:"primaryKey;autoIncrement:false"`
	DeploymentID  uint            `gorm:"column:deployment_id"`
	Revision      uint64          `gorm:"column:revision"`
	ExecutorNodes []TargetNodeRow `gorm:"foreignKey:ProjectID,RegionID;references:ProjectID,RegionID"`
}

// TableName returns the database table name.
func (TargetRow) TableName() string { return "of_compute_targets" }

// TargetNodeRow maps directly to of_compute_target_nodes.
type TargetNodeRow struct {
	ProjectID uint `gorm:"primaryKey;autoIncrement:false"`
	RegionID  uint `gorm:"primaryKey;autoIncrement:false"`
	NodeID    uint `gorm:"primaryKey;autoIncrement:false"`
}

// TableName returns the database table name.
func (TargetNodeRow) TableName() string { return "of_compute_target_nodes" }

// DeploymentRow maps directly to of_compute_deployments.
type DeploymentRow struct {
	ID             uint       `gorm:"primaryKey"`
	ProjectID      uint       `gorm:"column:project_id"`
	UploadID       uint64     `gorm:"column:upload_id"`
	Runtime        string     `gorm:"column:runtime"`
	PackageSHA256  string     `gorm:"column:package_sha256"`
	PackageSize    int64      `gorm:"column:package_size"`
	Source         string     `gorm:"column:source"`
	SourceRef      string     `gorm:"column:source_ref"`
	CreatedAt      time.Time  `gorm:"column:created_at"`
	LastTargetedAt *time.Time `gorm:"column:last_targeted_at"`
}

// TableName returns the database table name.
func (DeploymentRow) TableName() string { return "of_compute_deployments" }

// ReplicaRow maps directly to of_compute_replicas.
type ReplicaRow struct {
	DeploymentID   uint       `gorm:"primaryKey;autoIncrement:false"`
	ExecutorNodeID uint       `gorm:"column:executor_node_id;primaryKey;autoIncrement:false"`
	RegionID       uint       `gorm:"not null;default:0"`
	Revision       uint64     `gorm:"column:revision"`
	Attempt        uint64     `gorm:"column:attempt"`
	ReportSequence uint64     `gorm:"column:report_sequence"`
	ReadyUntil     *time.Time `gorm:"column:ready_until"`
	Serving        bool       `gorm:"column:serving"`
	RetireAt       *time.Time `gorm:"column:retire_at"`
}

// TableName returns the database table name.
func (ReplicaRow) TableName() string { return "of_compute_replicas" }

// EdgeAttachmentRow maps directly to of_compute_edge_attachments.
type EdgeAttachmentRow struct {
	ID              uint       `gorm:"primaryKey"`
	ComputeNodeID   uint       `gorm:"uniqueIndex:idx_of_compute_edge_node_edge;not null"`
	EdgeNodeID      uint       `gorm:"index:idx_of_compute_edge_lease;uniqueIndex:idx_of_compute_edge_node_edge;uniqueIndex:idx_of_compute_edge_service;not null"`
	ServiceName     string     `gorm:"size:128;uniqueIndex:idx_of_compute_edge_service;not null"`
	Transport       string     `gorm:"size:16;not null;default:'noise'"`
	SessionToken    string     `gorm:"size:128;not null;default:''"`
	RTTMs           int64      `gorm:"column:rtt_ms;not null;default:0"`
	ActiveStreams   int64      `gorm:"not null;default:0"`
	ComputeVerified bool       `gorm:"not null;default:false"`
	RelayVerified   bool       `gorm:"not null;default:false"`
	LastError       string     `gorm:"type:text;not null;default:''"`
	LeaseExpiresAt  time.Time  `gorm:"index:idx_of_compute_edge_lease;not null"`
	ObservedAt      *time.Time `gorm:"column:observed_at"`
	CreatedAt       time.Time  `gorm:"column:created_at"`
	UpdatedAt       time.Time  `gorm:"column:updated_at"`
}

// TableName returns the database table name.
func (EdgeAttachmentRow) TableName() string { return "of_compute_edge_attachments" }

// AssignmentRow projects a deployment assignment for a compute executor.
type AssignmentRow struct {
	DeploymentRow
	Revision          uint64 `gorm:"column:revision"`
	Attempt           uint64 `gorm:"column:attempt"`
	RuntimeGeneration uint64 `gorm:"column:runtime_generation"`
	Active            bool   `gorm:"column:active"`
	Target            bool   `gorm:"column:target"`
}

// DeploymentViewRow couples a deployment with its replica preparation records.
type DeploymentViewRow struct {
	DeploymentRow
	Replicas       []ReplicaRow
	PackageRetired bool
}

// ProjectListFilter describes project pagination and search filters.
type ProjectListFilter struct {
	Before uint
	Limit  int
	Offset int
	Search string
	Status string
	Sort   string
}

// TargetReleaseRow projects an active non-stopped regional target.
type TargetReleaseRow struct {
	ProjectID    uint   `gorm:"column:project_id"`
	RegionID     uint   `gorm:"column:region_id"`
	DeploymentID uint   `gorm:"column:deployment_id"`
	Revision     uint64 `gorm:"column:revision"`
}

// ServingReplicaRow projects a live serving replica for routing assembly.
type ServingReplicaRow struct {
	ProjectID      uint      `gorm:"column:project_id"`
	DeploymentID   uint      `gorm:"column:deployment_id"`
	ExecutorNodeID uint      `gorm:"column:executor_node_id"`
	RegionID       uint      `gorm:"column:region_id"`
	ReadyUntil     time.Time `gorm:"column:ready_until"`
}
