// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	colTunnelID       = "tunnel_id"
	colEdgeNodeID     = "edge_node_id"
	colState          = "state"
	colRelayRTTMs     = "rtt_ms"
	colLeaseExpiresAt = "lease_expires_at"
	colUpdatedAt      = "updated_at"
)

// ListTunnels returns all logical tunnels ordered newest first.
func ListTunnels(ctx context.Context) ([]Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []tunnelRow
	if err := conn.Order("id desc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return tunnelsFromRows(rows), nil
}

// GetTunnelByID loads one tunnel by primary key.
func GetTunnelByID(ctx context.Context, id uint) (*Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var row tunnelRow
	if err := conn.First(&row, id).Error; err != nil {
		return nil, err
	}
	return (*Tunnel)(&row), nil
}

// GetTunnelByAccessToken loads one tunnel by access token.
func GetTunnelByAccessToken(ctx context.Context, token string) (*Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var row tunnelRow
	if err := conn.Where("access_token = ?", token).First(&row).Error; err != nil {
		return nil, err
	}
	return (*Tunnel)(&row), nil
}

// CreateTunnel inserts a new logical tunnel while locking its referenced owner region.
func CreateTunnel(ctx context.Context, tunnel *Tunnel) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if tunnel.RegionID != nil {
			if err := cpnode.LockRegionForReference(txCtx, tunnel.OwnerUserID, *tunnel.RegionID); err != nil {
				return err
			}
		}
		return db.DB(txCtx).Create((*tunnelRow)(tunnel)).Error
	})
}

// UpdateTunnelFields updates selected tunnel fields while locking any referenced owner region.
func UpdateTunnelFields(ctx context.Context, tunnel *Tunnel, fields ...string) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if tunnel.RegionID != nil {
			if err := cpnode.LockRegionForReference(txCtx, tunnel.OwnerUserID, *tunnel.RegionID); err != nil {
				return err
			}
		}
		tx := db.DB(txCtx)
		row := (*tunnelRow)(tunnel)
		if len(fields) == 0 {
			return tx.Save(row).Error
		}
		return tx.Model(row).Select(fields).Updates(row).Error
	})
}

// UpdateTunnelColumns applies partial column updates on a tunnel. Empty maps are no-ops.
func UpdateTunnelColumns(ctx context.Context, tunnel *Tunnel, changes map[string]any) error {
	if tunnel == nil || len(changes) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model((*tunnelRow)(tunnel)).Updates(changes).Error
}

// DeleteTunnel removes a tunnel along with its connectors, attachments, and L4 services atomically.
func DeleteTunnel(ctx context.Context, id uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if err := tx.Where("tunnel_id = ?", id).Delete(&tunnelAttachmentRow{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tunnel_id = ?", id).Delete(&tunnelConnectorRow{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tunnel_id = ?", id).Delete(&tunnelServiceRow{}).Error; err != nil {
			return err
		}
		return tx.Delete(&tunnelRow{}, id).Error
	})
}

// ListTunnelConnectors returns tunnel connectors optionally filtered by tunnelID.
func ListTunnelConnectors(ctx context.Context, tunnelID uint) ([]TunnelConnector, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Order("last_seen_at desc, id desc")
	if tunnelID > 0 {
		q = q.Where("tunnel_id = ?", tunnelID)
	}
	var rows []tunnelConnectorRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return tunnelConnectorsFromRows(rows), nil
}

// GetTunnelConnectorByConnectorID loads one connector by its string connector_id.
func GetTunnelConnectorByConnectorID(ctx context.Context, connectorID string) (*TunnelConnector, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var row tunnelConnectorRow
	if err := conn.Where("connector_id = ?", connectorID).First(&row).Error; err != nil {
		return nil, err
	}
	return (*TunnelConnector)(&row), nil
}

// UpsertTunnelConnector inserts or updates a non-revoked connector belonging to the tunnel.
func UpsertTunnelConnector(ctx context.Context, connector *TunnelConnector, heartbeat bool) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	columns := []string{"hostname", "os_arch", "public_ip", "version", "engine_version", "contract_version",
		"capabilities_json", "last_seen_at", colUpdatedAt}
	if heartbeat {
		columns = append(columns, "applied_revision", "status", "last_error", "connected_relays_json", "draining")
	}
	table := (tunnelConnectorRow{}).TableName()
	result := conn.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "connector_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Eq{Column: clause.Column{Table: table, Name: colTunnelID}, Value: connector.TunnelID},
			clause.Eq{Column: clause.Column{Table: table, Name: "revoked_at"}, Value: nil},
		}},
	}).Create((*tunnelConnectorRow)(connector))
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

// UpdateTunnelConnectorColumns updates specific columns of a connector by primary key.
func UpdateTunnelConnectorColumns(ctx context.Context, id uint, changes map[string]any) error {
	if len(changes) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&tunnelConnectorRow{}).Where("id = ?", id).Updates(changes).Error
}

// CountActiveTunnelConnectors counts non-revoked connectors seen on or after minSeenAt.
func CountActiveTunnelConnectors(ctx context.Context, tunnelID uint, minSeenAt time.Time, excludeConnectorID string) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	q := conn.Model(&tunnelConnectorRow{}).
		Where("tunnel_id = ? AND revoked_at IS NULL AND last_seen_at IS NOT NULL AND last_seen_at >= ?", tunnelID, minSeenAt.UTC())
	if excludeConnectorID != "" {
		q = q.Where("connector_id <> ?", excludeConnectorID)
	}
	var count int64
	err := q.Count(&count).Error
	return count, err
}

// ListTunnelAttachments returns tunnel attachments filtered by optional tunnelID and connectorID.
func ListTunnelAttachments(ctx context.Context, tunnelID uint, connectorID string) ([]TunnelAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Order("rtt_ms asc, id asc")
	if tunnelID > 0 {
		q = q.Where("tunnel_id = ?", tunnelID)
	}
	if connectorID != "" {
		q = q.Where("connector_id = ?", connectorID)
	}
	var rows []tunnelAttachmentRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return tunnelAttachmentsFromRows(rows), nil
}

// ReconcileConnectorAttachments upserts negotiated attachments and drains deselected edges atomically.
func ReconcileConnectorAttachments(ctx context.Context, connectorID string, desired []TunnelAttachment) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		keepEdgeIDs := make([]uint, 0, len(desired))
		for i := range desired {
			item := &desired[i]
			keepEdgeIDs = append(keepEdgeIDs, item.EdgeNodeID)
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "connector_id"}, {Name: colEdgeNodeID}},
				DoUpdates: clause.AssignmentColumns([]string{
					colTunnelID,
					"service_name",
					"session_token",
					"transport",
					"primary_link",
					colState,
					colRelayRTTMs,
					"relay_verified_at",
					colLeaseExpiresAt,
					colUpdatedAt,
				}),
			}).Create((*tunnelAttachmentRow)(item)).Error; err != nil {
				return err
			}
		}

		q := tx.Model(&tunnelAttachmentRow{}).Where("connector_id = ? AND state IN ?", connectorID,
			[]string{TunnelAttachmentStateConnecting, TunnelAttachmentStateActive})
		if len(keepEdgeIDs) > 0 {
			q = q.Where("edge_node_id NOT IN ?", keepEdgeIDs)
		}
		return q.Updates(map[string]any{
			colState:       TunnelAttachmentStateDraining,
			"primary_link": false,
			colUpdatedAt:   time.Now().UTC(),
		}).Error
	})
}

// VerifiedAttachmentProof is a relay-reported liveness proof for an active connector tunnel.
type VerifiedAttachmentProof struct {
	ConnectorID   string
	ServiceName   string
	RTTMs         int
	ActiveStreams int
}

// ReconcileEdgeTunnelAttachments activates or stales lease-scoped attachments for edgeID.
func ReconcileEdgeTunnelAttachments(ctx context.Context, edgeID uint, proofs []VerifiedAttachmentProof, now time.Time) (bool, error) {
	now = now.UTC()
	changed := false
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		var existing []tunnelAttachmentRow
		q := tx.Where("edge_node_id = ? AND lease_expires_at > ? AND state <> ?", edgeID, now, TunnelAttachmentStateStale)
		if err := q.Find(&existing).Error; err != nil {
			return err
		}
		byConnector := make(map[string]tunnelAttachmentRow, len(existing))
		for _, att := range existing {
			byConnector[att.ConnectorID] = att
		}

		verifiedConnectors := make(map[string]struct{}, len(proofs))
		for _, proof := range proofs {
			att, ok := byConnector[proof.ConnectorID]
			if !ok || att.ServiceName != proof.ServiceName {
				continue
			}
			verifiedConnectors[proof.ConnectorID] = struct{}{}
			nextState := att.State
			if nextState == TunnelAttachmentStateConnecting || nextState == TunnelAttachmentStateStale {
				nextState = TunnelAttachmentStateActive
				changed = true
			}
			updates := map[string]any{
				colState:            nextState,
				"active_streams":    max(0, proof.ActiveStreams),
				"relay_verified_at": now,
				colUpdatedAt:        now,
			}
			if err := tx.Model(&tunnelAttachmentRow{}).Where("id = ? AND service_name = ?", att.ID, att.ServiceName).Updates(updates).Error; err != nil {
				return err
			}
		}

		for _, att := range existing {
			if _, ok := verifiedConnectors[att.ConnectorID]; ok {
				continue
			}
			if att.State == TunnelAttachmentStateActive || att.State == TunnelAttachmentStateDraining {
				changed = true
				if err := tx.Model(&tunnelAttachmentRow{}).Where("id = ? AND service_name = ? AND state = ?", att.ID, att.ServiceName, att.State).Updates(map[string]any{
					colState:     TunnelAttachmentStateStale,
					colUpdatedAt: now,
				}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	return changed, err
}

// DeleteTunnelAttachmentsByConnector removes all attachments recorded for connectorID.
func DeleteTunnelAttachmentsByConnector(ctx context.Context, connectorID string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Where("connector_id = ?", connectorID).Delete(&tunnelAttachmentRow{}).Error
}

// ListTunnelServices returns L4 tunnel services optionally filtered by tunnelID.
func ListTunnelServices(ctx context.Context, tunnelID uint) ([]TunnelService, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Order("id asc")
	if tunnelID > 0 {
		q = q.Where("tunnel_id = ?", tunnelID)
	}
	var rows []tunnelServiceRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return tunnelServicesFromRows(rows), nil
}

// GetTunnelServiceByID loads a single tunnel L4 service by primary key.
func GetTunnelServiceByID(ctx context.Context, id uint) (*TunnelService, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var row tunnelServiceRow
	if err := conn.First(&row, id).Error; err != nil {
		return nil, err
	}
	return (*TunnelService)(&row), nil
}

// CreateTunnelService inserts a new tunnel L4 service.
func CreateTunnelService(ctx context.Context, service *TunnelService) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*tunnelServiceRow)(service)).Error
}

// UpdateTunnelServiceFields updates selected fields of an L4 tunnel service.
func UpdateTunnelServiceFields(ctx context.Context, service *TunnelService, fields ...string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	row := (*tunnelServiceRow)(service)
	if len(fields) == 0 {
		return conn.Save(row).Error
	}
	return conn.Model(row).Select(fields).Updates(row).Error
}

// DeleteTunnelService deletes an L4 tunnel service by ID.
func DeleteTunnelService(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&tunnelServiceRow{}, id).Error
}
