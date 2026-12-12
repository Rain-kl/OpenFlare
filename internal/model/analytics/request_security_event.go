// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import "time"

// MaxRequestEvents bounds one evidence set, including policy decisions without rules.
const MaxRequestEvents = 32

// RequestSecurityEvent holds a single observation, never the raw request or
// the final disposition. Its parent key and timestamp come from the access log.
type RequestSecurityEvent struct {
	EventID       string    `gorm:"column:event_id"`
	AccessLogID   uint64    `gorm:"column:access_log_id"`
	RequestID     string    `gorm:"column:request_id"`
	NodeID        string    `gorm:"column:node_id"`
	LoggedAt      time.Time `gorm:"column:logged_at"`
	Ordinal       int16     `gorm:"column:ordinal"`
	FlowID        int64     `gorm:"column:flow_id"`
	FlowNodeID    string    `gorm:"column:flow_node_id"`
	Reason        string    `gorm:"column:reason"`
	AttackGroupID *int64    `gorm:"column:attack_group_id"`
	RuleID        *uint32   `gorm:"column:rule_id"`
	RuleLevel     string    `gorm:"column:rule_level"`
}

// TableName returns the physical evidence table.
func (RequestSecurityEvent) TableName() string {
	return "of_request_security_events"
}

// InsertColumns defines the column order for native inserts and scans.
func (RequestSecurityEvent) InsertColumns() string {
	return "event_id, access_log_id, request_id, node_id, logged_at, ordinal, flow_id, flow_node_id, reason, attack_group_id, rule_id, rule_level"
}

// BatchInsertSQL returns the native batch writer prefix.
func (e RequestSecurityEvent) BatchInsertSQL() string {
	return "INSERT INTO " + e.TableName() + " (" + e.InsertColumns() + ")"
}
