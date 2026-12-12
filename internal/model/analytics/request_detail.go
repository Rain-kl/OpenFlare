// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import "time"

// PendingRequestDetail is a controller-only, disposable attachment. It must
// never participate in serialization, summary storage or recovery manifests.
type PendingRequestDetail struct {
	Projection      string `json:"-"`
	ExpiresAtUnixUs int64  `json:"-"`
}

// String hides even whitelisted data in diagnostics.
func (PendingRequestDetail) String() string { return "[request detail omitted]" }

// GoString hides the projection in Go-syntax diagnostics.
func (p PendingRequestDetail) GoString() string { return p.String() }

// RequestDetail is the separately expiring projection of a confirmed request.
// Its identity is copied from the parent, never from the uploaded attachment.
type RequestDetail struct {
	AccessLogID         uint64    `gorm:"column:access_log_id;primaryKey;autoIncrement:false"`
	LoggedAt            time.Time `gorm:"column:logged_at;primaryKey"`
	RequestID           string    `gorm:"column:request_id"`
	NodeID              string    `gorm:"column:node_id"`
	SiteRouteID         uint64    `gorm:"column:site_route_id"`
	SiteReleaseSequence int64     `gorm:"column:site_release_sequence"`
	SitePayloadChecksum string    `gorm:"column:site_payload_checksum"`
	ExpiresAtUnixUs     int64     `gorm:"column:expires_at_unix_us"`
	Projection          string    `gorm:"column:detail_json" json:"-"`
}

// TableName identifies the short-lived table on each log backend.
func (RequestDetail) TableName() string { return "of_request_details" }

// InsertColumns defines the log backend's native column order.
func (RequestDetail) InsertColumns() string {
	return "access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json"
}

// BatchInsertSQL is used by the native batch writer.
func (d RequestDetail) BatchInsertSQL() string {
	return "INSERT INTO " + d.TableName() + " (" + d.InsertColumns() + ")"
}
