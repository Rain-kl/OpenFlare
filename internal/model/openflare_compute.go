// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package model

import "time"

// ComputeProject holds the release intent and the active deployment pointer.
type ComputeProject struct {
	ID                  uint            `json:"id" gorm:"primaryKey"`
	OwnerUserID         uint64          `json:"-" gorm:"not null;default:0;index:idx_of_compute_projects_owner"`
	Name                string          `json:"name"`
	PendingDeploymentID *uint           `json:"pending_deployment_id"`
	ActiveDeploymentID  *uint           `json:"active_deployment_id"`
	IntentRevision      uint64          `json:"intent_revision"`
	ReleaseSequence     uint64          `json:"release_sequence"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	Targets             []ComputeTarget `json:"targets,omitempty" gorm:"-"`
}

// TableName returns the database table.
func (ComputeProject) TableName() string { return "of_compute_projects" }

// ComputeTarget is the requested package for one execution region. Zero means the owner's main region.
type ComputeTarget struct {
	ProjectID    uint   `json:"-" gorm:"primaryKey;autoIncrement:false"`
	RegionID     uint   `json:"region_id" gorm:"primaryKey;autoIncrement:false"`
	DeploymentID uint   `json:"deployment_id"`
	Revision     uint64 `json:"revision"`
}

// TableName returns the table of requested regional deployments.
func (ComputeTarget) TableName() string { return "of_compute_targets" }

// ComputeRelease identifies a published deployment independently of executor readiness.
type ComputeRelease struct {
	ProjectID       uint   `json:"project_id"`
	DeploymentID    uint   `json:"deployment_id"`
	ReleaseSequence uint64 `json:"release_sequence"`
	RegionID        uint   `json:"region_id,omitempty"`
	Rolling         bool   `json:"rolling,omitempty"`
}

// ComputeDeployment identifies an immutable package and its initial executor.
type ComputeDeployment struct {
	ID             uint              `json:"id" gorm:"primaryKey"`
	ProjectID      uint              `json:"project_id"`
	ExecutorNodeID uint              `json:"executor_node_id"`
	Placement      *ComputePlacement `json:"placement,omitempty" gorm:"serializer:json;type:text"`
	UploadID       uint64            `json:"-"`
	Runtime        string            `json:"runtime"`
	PackageSHA256  string            `json:"package_sha256"`
	PackageSize    int64             `json:"package_size"`
	Source         string            `json:"source"`
	SourceRef      string            `json:"source_ref"`
	CreatedAt      time.Time         `json:"created_at"`
	DrainingUntil  *time.Time        `json:"-"`
	LastTargetedAt *time.Time        `json:"-"`
}

// TableName returns the database table.
func (ComputeDeployment) TableName() string { return "of_compute_deployments" }

// ComputePreparation tracks freshness independently of the immutable package.
type ComputePreparation struct {
	DeploymentID   uint       `json:"deployment_id" gorm:"primaryKey;autoIncrement:false"`
	ExecutorNodeID uint       `json:"executor_node_id,omitempty" gorm:"column:executor_node_id;primaryKey;autoIncrement:false"`
	Revision       uint64     `json:"revision"`
	Attempt        uint64     `json:"attempt"`
	ReportSequence uint64     `json:"-"`
	ReadyUntil     *time.Time `json:"ready_until"`
	ReservedUntil  *time.Time `json:"reserved_until,omitempty"`
	RegionID       *uint      `json:"region_id,omitempty"`
	Serving        bool       `json:"serving,omitempty"`
	RetireAt       *time.Time `json:"-"`
}

// TableName returns the database table.
func (ComputePreparation) TableName() string { return "of_compute_replicas" }

// ComputeAssignment describes a node's current prepare or active assignment.
type ComputeAssignment struct {
	ComputeDeployment
	Revision uint64 `json:"revision"`
	Attempt  uint64 `json:"attempt"`
	Active   bool   `json:"active"`
	Target   bool   `json:"-"`
}

// ComputeDeploymentView adds the last preparation state to the deployment history.
type ComputeDeploymentView struct {
	ComputeDeployment
	Preparation    ComputePreparation   `json:"preparation" gorm:"-"`
	Replicas       []ComputePreparation `json:"replicas,omitempty" gorm:"-"`
	PackageRetired bool                 `json:"package_retired" gorm:"-"`
}
