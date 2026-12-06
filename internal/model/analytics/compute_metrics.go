// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import "time"

// ComputeExecutionSample holds deltas since the executor last reported.
type ComputeExecutionSample struct {
	DeploymentID  uint   `json:"deployment_id"`
	Executions    uint64 `json:"executions"`
	Failures      uint64 `json:"failures"`
	Cancelled     uint64 `json:"cancelled"`
	CPUMicros     uint64 `json:"cpu_micros"`
	ElapsedMicros uint64 `json:"elapsed_micros"`
}

// ComputeMetricSnapshot attributes an execution sample to a project and node.
type ComputeMetricSnapshot struct {
	ID                     uint64
	ProjectID              uint
	NodeID                 string
	CapturedAt             time.Time
	ComputeExecutionSample `gorm:"embedded"`
}

// TableName identifies the execution metrics table.
func (ComputeMetricSnapshot) TableName() string { return "of_compute_metric_snapshots" }

// InsertColumns returns the column order used for batch writes and migration.
func (ComputeMetricSnapshot) InsertColumns() string {
	return "id, project_id, node_id, captured_at, deployment_id, executions, failures, cancelled, cpu_micros, elapsed_micros"
}

// ComputeMetricBucket totals executions for a time interval.
type ComputeMetricBucket struct {
	BucketEpoch   int64  `json:"bucket_epoch"`
	Executions    uint64 `json:"executions"`
	Failures      uint64 `json:"failures"`
	Cancelled     uint64 `json:"cancelled"`
	CPUMicros     uint64 `json:"cpu_micros"`
	ElapsedMicros uint64 `json:"elapsed_micros"`
}

// ComputeMetricQuery scopes the executor metrics shown for a project.
type ComputeMetricQuery struct {
	ProjectID     uint
	DeploymentID  uint
	NodeID        string
	Since         time.Time
	BucketSeconds int64
}
