// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

import (
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/nodeops"
)

// OpenFlarePingTask is a GORM schema fixture for tests.
type OpenFlarePingTask struct {
	ID        uint                    `json:"id" gorm:"primaryKey;autoIncrement"`
	Weight    int                     `json:"weight" gorm:"column:weight;not null;default:0;index"`
	Name      string                  `json:"name" gorm:"column:name;size:255;not null;index"`
	Clients   nodeops.StringSliceJSON `json:"clients" gorm:"column:clients;type:text;not null;default:'[]'"`
	DefaultOn bool                    `json:"default_on" gorm:"column:all_clients;not null;default:false"`
	Type      string                  `json:"type" gorm:"column:type;size:16;not null;default:'icmp'"`
	Target    string                  `json:"target" gorm:"column:target;size:255;not null"`
	Interval  int                     `json:"interval" gorm:"column:interval;not null;default:60"`
	CreatedAt time.Time               `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt time.Time               `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the GORM table name.
func (OpenFlarePingTask) TableName() string {
	return "of_ping_tasks"
}

// OpenFlareExecTask is a GORM schema fixture for tests.
type OpenFlareExecTask struct {
	TaskID    string                    `json:"task_id" gorm:"column:task_id;size:64;primaryKey"`
	Clients   nodeops.StringSliceJSON   `json:"clients" gorm:"column:clients;type:text;not null;default:'[]'"`
	Command   string                    `json:"command" gorm:"column:command;type:text;not null"`
	CreatedBy uint                      `json:"created_by" gorm:"column:created_by;not null;default:0"`
	CreatedAt time.Time                 `json:"created_at" gorm:"column:created_at;autoCreateTime"`
	Results   []OpenFlareExecTaskResult `json:"results,omitempty" gorm:"-"`
}

// TableName returns the GORM table name.
func (OpenFlareExecTask) TableName() string {
	return "of_exec_tasks"
}

// OpenFlareExecTaskResult is a GORM schema fixture for tests.
type OpenFlareExecTaskResult struct {
	ID         uint       `json:"id,omitempty" gorm:"primaryKey;autoIncrement"`
	TaskID     string     `json:"task_id" gorm:"column:task_id;size:64;not null;index"`
	Client     string     `json:"client" gorm:"column:client;size:64;not null;index"`
	Result     string     `json:"result" gorm:"column:result;type:text;not null;default:''"`
	ExitCode   *int       `json:"exit_code" gorm:"column:exit_code"`
	FinishedAt *time.Time `json:"finished_at" gorm:"column:finished_at"`
	CreatedAt  time.Time  `json:"created_at" gorm:"column:created_at;autoCreateTime"`
}

// TableName returns the GORM table name.
func (OpenFlareExecTaskResult) TableName() string {
	return "of_exec_task_results"
}
