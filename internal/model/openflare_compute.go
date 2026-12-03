// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package model

import "time"

// ComputeProject holds the application metadata, release revision, and regional targets.
type ComputeProject struct {
	ID                uint            `json:"id" gorm:"primaryKey"`
	OwnerUserID       uint64          `json:"owner_user_id,string" gorm:"not null;default:0;index:idx_of_compute_projects_owner" swaggertype:"string"`
	Name              string          `json:"name"`
	IntentRevision    uint64          `json:"intent_revision"`
	Stopped           bool            `json:"stopped" gorm:"not null;default:false"`
	RuntimeGeneration uint64          `json:"-" gorm:"not null;default:0"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
	Targets           []ComputeTarget `json:"targets,omitempty" gorm:"-"`
}

// TableName returns the database table.
func (ComputeProject) TableName() string { return "of_compute_projects" }

// ComputeTarget is the requested package for one execution region. Zero means the owner's main region.
type ComputeTarget struct {
	ProjectID     uint                `json:"-" gorm:"primaryKey;autoIncrement:false"`
	RegionID      uint                `json:"region_id" gorm:"primaryKey;autoIncrement:false"`
	DeploymentID  uint                `json:"deployment_id"`
	Revision      uint64              `json:"revision"`
	ExecutorNodes []ComputeTargetNode `json:"executor_nodes,omitempty" gorm:"foreignKey:ProjectID,RegionID;references:ProjectID,RegionID"`
}

// TableName returns the table of requested regional deployments.
func (ComputeTarget) TableName() string { return "of_compute_targets" }

// ComputeTargetNode limits a regional deployment to a specific executor.
type ComputeTargetNode struct {
	ProjectID uint `json:"-" gorm:"primaryKey;autoIncrement:false"`
	RegionID  uint `json:"-" gorm:"primaryKey;autoIncrement:false"`
	NodeID    uint `json:"node_id" gorm:"primaryKey;autoIncrement:false"`
}

// TableName returns the table of explicitly selected deployment nodes.
func (ComputeTargetNode) TableName() string { return "of_compute_target_nodes" }

// ComputeRelease identifies a published deployment for Edge heartbeat responses.
type ComputeRelease struct {
	ProjectID       uint   `json:"project_id"`
	DeploymentID    uint   `json:"deployment_id"`
	ReleaseSequence uint64 `json:"release_sequence"`
	RegionID        uint   `json:"region_id,omitempty"`
	Rolling         bool   `json:"rolling,omitempty"`
}

// ComputeDeployment identifies an immutable package stored for deployment.
type ComputeDeployment struct {
	ID             uint       `json:"id" gorm:"primaryKey"`
	ProjectID      uint       `json:"project_id"`
	UploadID       uint64     `json:"-"`
	Runtime        string     `json:"runtime"`
	PackageSHA256  string     `json:"package_sha256"`
	PackageSize    int64      `json:"package_size"`
	Source         string     `json:"source"`
	SourceRef      string     `json:"source_ref"`
	CreatedAt      time.Time  `json:"created_at"`
	LastTargetedAt *time.Time `json:"-"`
}

// TableName returns the database table.
func (ComputeDeployment) TableName() string { return "of_compute_deployments" }

// ComputePreparation tracks an executor's assignment, readiness lease, and serving state.
type ComputePreparation struct {
	DeploymentID   uint       `json:"deployment_id" gorm:"primaryKey;autoIncrement:false"`
	ExecutorNodeID uint       `json:"executor_node_id,omitempty" gorm:"column:executor_node_id;primaryKey;autoIncrement:false"`
	RegionID       uint       `json:"region_id" gorm:"not null;default:0"`
	Revision       uint64     `json:"revision"`
	Attempt        uint64     `json:"attempt"`
	ReportSequence uint64     `json:"-"`
	ReadyUntil     *time.Time `json:"ready_until"`
	Serving        bool       `json:"serving,omitempty"`
	RetireAt       *time.Time `json:"-"`
}

// TableName returns the database table.
func (ComputePreparation) TableName() string { return "of_compute_replicas" }

// ComputeAssignment describes a node's current target or draining assignment.
type ComputeAssignment struct {
	ComputeDeployment
	Revision          uint64 `json:"revision"`
	Attempt           uint64 `json:"attempt"`
	RuntimeGeneration uint64 `json:"runtime_generation,omitempty"`
	Active            bool   `json:"active"`
	Target            bool   `json:"-"`
}

// ComputeDeploymentView adds replica serving and readiness state to the deployment history.
type ComputeDeploymentView struct {
	ComputeDeployment
	Replicas       []ComputePreparation `json:"replicas,omitempty" gorm:"-"`
	PackageRetired bool                 `json:"package_retired" gorm:"-"`
}
