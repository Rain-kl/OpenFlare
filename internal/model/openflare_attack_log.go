// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package model

import "time"

// OpenFlareAttackEvent groups matching requests from one source to one host in a time window.
type OpenFlareAttackEvent struct {
	RemoteAddr string `json:"remote_addr"`
	Host       string `json:"host"`
	BucketUnix int64  `json:"bucket_unix"`
	FirstUnix  int64  `json:"first_unix"`
	LastUnix   int64  `json:"last_unix"`
	Count      int64  `json:"count"`
}

// SecurityIncident joins consecutive matching requests in a bounded observation
// window. It is neither a stable detection event nor an assertion of identity.
type SecurityIncident struct {
	SiteRouteID    uint64
	Host           string
	RemoteAddr     string
	Region         string
	FirstUs        int64
	LastUs         int64
	Requests       int64
	Blocked        int64
	DetectionCount int64
	Truncated      int64
}

// IncidentQuery uses an explicit observation clock to keep state filters,
// pagination, and the rendered status on the same instant.
type IncidentQuery struct {
	Since, Until   time.Time
	ActiveSince    time.Time
	State          string
	Page, PageSize int
}

// IncidentGap ends an incident once the full silence period has elapsed.
const IncidentGap = 5 * time.Minute

// SiteObservations holds one hour of attributed security activity.
type SiteObservations struct {
	SiteRouteID uint64
	LastUs      int64
	Ongoing     int64
	Blocked     int64
	Requests    int64
}
