// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import "time"

// TemporalEvidence is an investigation fact, not an enforcement event.
// LoggedAt is the last event time; AvailableAtUnixUs records when analysis
// completed. Links contain only the bounded tail of stable request IDs.
type TemporalEvidence struct {
	EvidenceID        string    `gorm:"column:evidence_id"`
	LoggedAt          time.Time `gorm:"column:logged_at"`
	StartedAtUnixUs   int64     `gorm:"column:started_at_unix_us"`
	AvailableAtUnixUs int64     `gorm:"column:available_at_unix_us"`
	SiteRouteID       uint64    `gorm:"column:site_route_id"`
	Host              string    `gorm:"column:host"`
	RemoteAddr        string    `gorm:"column:remote_addr"`
	NodeID            string    `gorm:"column:node_id"`
	Scenario          string    `gorm:"column:scenario"`
	ScenarioVersion   string    `gorm:"column:scenario_version"`
	EventCount        int32     `gorm:"column:event_count"`
	RequestIDs        string    `gorm:"column:request_ids"`
}

// TableName identifies the same logical table on all log backends.
func (TemporalEvidence) TableName() string { return "of_temporal_evidence" }

// InsertColumns fixes the column order for inserts and cursor reads.
func (TemporalEvidence) InsertColumns() string {
	return "evidence_id, logged_at, started_at_unix_us, available_at_unix_us, site_route_id, host, remote_addr, node_id, scenario, scenario_version, event_count, request_ids"
}

// BatchInsertSQL is the native ClickHouse batch prefix.
func (r TemporalEvidence) BatchInsertSQL() string {
	return "INSERT INTO " + r.TableName() + " (" + r.InsertColumns() + ")"
}

// TemporalQuery uses an exclusive (event time, ID) cursor for migration and
// a separate upper bound on evidence availability for historical views.
type TemporalQuery struct {
	RemoteAddr, Host, RequestID string
	SiteRouteID                 uint64
	Since, Until, AsOf          time.Time
	Before                      time.Time
	BeforeID                    string
	Limit                       int
}

// PathScanScenario can describe unmatched hosts without a site route.
const PathScanScenario = "openflare/path-scan"
