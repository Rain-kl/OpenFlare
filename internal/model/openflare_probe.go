// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package model

import "time"

// OpenFlarePingRecord stores a single latency probe measurement in logstore (mirrors Komari PingRecord).
type OpenFlarePingRecord struct {
	ID         uint64    `json:"id,omitempty" gorm:"column:id;primaryKey"`
	NodeID     string    `json:"node_id" gorm:"column:node_id;index;size:64;not null"`
	TaskID     uint      `json:"task_id" gorm:"column:task_id;index;not null"`
	RecordedAt time.Time `json:"recorded_at" gorm:"column:recorded_at;index;not null"`
	Value      int       `json:"value" gorm:"column:value;not null;default:-1"`
	CreatedAt  time.Time `json:"created_at" gorm:"column:created_at;autoCreateTime"`
}

// TableName returns the table name.
func (OpenFlarePingRecord) TableName() string {
	return "of_node_ping_records"
}
