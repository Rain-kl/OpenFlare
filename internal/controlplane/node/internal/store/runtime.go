// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RuntimeState is the normalized runtime data from an authenticated node report.
type RuntimeState struct {
	Status                    string
	OpenrestyStatus           string
	Name                      string
	IP                        string
	ASN                       uint32
	ASNOrg                    string
	GeoName                   string
	GeoSource                 string
	Version                   string
	ExtVersion                string
	Engine                    string
	ContractVersion           int
	CapabilitiesJSON          string
	HostFingerprint           string
	ComputeInvokeSocket       string
	OFCPeerPort               uint16
	TunnelIngressLivePort     uint16
	OFCPeerCertificate        string
	OFCPeerLinksJSON          string
	OFCPeerLinksAt            *time.Time
	OpenrestyMessage          string
	OpenrestyConnections      int64
	CurrentVersion            string
	LastError                 string
	UpdateRequested           bool
	UpdateChannel             string
	UpdateTag                 string
	RestartOpenrestyRequested bool
	GeoLatitude               *float64
	GeoLongitude              *float64
	LastSeenAt                *time.Time
	ComputeCapacityJSON       string
	ComputeCapacityAt         *time.Time
}

// SaveRuntime updates runtime fields while the authenticated engine and token still match.
func SaveRuntime(ctx context.Context, id uint, accessToken, engine, status, runtimeStatus string, lastSeenAt *time.Time, changes map[string]any) (*OpenFlareNode, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := conn.Model(&openFlareNodeRow{}).
		Where("id = ? AND engine = ? AND access_token = ?", id, engine, accessToken)
	previous := &openFlareNodeRow{Status: status, OpenrestyStatus: runtimeStatus, LastSeenAt: lastSeenAt}
	row, err := updateOpenFlareNodeRuntime(query, previous, changes)
	if err != nil {
		return nil, err
	}
	return (*OpenFlareNode)(row), nil
}

func updateOpenFlareNodeRuntime(query *gorm.DB, previous *openFlareNodeRow, changes map[string]any) (*openFlareNodeRow, error) {
	for {
		if previous == nil {
			previous = new(openFlareNodeRow)
			if err := query.Session(&gorm.Session{}).
				Select(columnNodeID, "name", "node_type", "status", "openresty_status", "last_seen_at", "quarantined_at").
				Take(previous).Error; err != nil {
				return nil, err
			}
		}
		result := query.Session(&gorm.Session{}).
			Where("status = ? AND openresty_status = ?", previous.Status, previous.OpenrestyStatus).
			Updates(changes)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 0 {
			return previous, nil
		}
		previous = nil
	}
}

// MarkExpiredOffline claims newly expired nodes before notifying subscribers.
func MarkExpiredOffline(ctx context.Context, now time.Time) ([]OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []openFlareNodeRow
	err := conn.Model(&rows).Clauses(clause.Returning{Columns: []clause.Column{
		{Name: columnNodeID}, {Name: "name"}, {Name: "node_type"},
	}}).
		Where("status = ? AND (quarantined_at IS NULL OR quarantined_at = ?)", "online", time.Time{}).
		Where("last_seen_at < ? AND last_seen_at <> ?", now.Add(-OpenFlareNodeHeartbeatTimeout), time.Time{}).
		UpdateColumn("status", "offline").Error
	if err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(rows), nil
}
