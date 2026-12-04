// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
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
func ListTunnels(ctx context.Context) ([]model.Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var tunnels []model.Tunnel
	if err := conn.Order("id desc").Find(&tunnels).Error; err != nil {
		return nil, err
	}
	return tunnels, nil
}

// GetTunnelByID loads one tunnel by primary key.
func GetTunnelByID(ctx context.Context, id uint) (*model.Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var tunnel model.Tunnel
	if err := conn.First(&tunnel, id).Error; err != nil {
		return nil, err
	}
	return &tunnel, nil
}

// GetTunnelByAccessToken loads one tunnel by access token.
func GetTunnelByAccessToken(ctx context.Context, token string) (*model.Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var tunnel model.Tunnel
	if err := conn.Where("access_token = ?", token).First(&tunnel).Error; err != nil {
		return nil, err
	}
	return &tunnel, nil
}

// CreateTunnel inserts a new logical tunnel while locking its referenced owner region.
func CreateTunnel(ctx context.Context, tunnel *model.Tunnel) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if tunnel.RegionID != nil {
			if err := cpnode.LockRegionForReference(txCtx, tunnel.OwnerUserID, *tunnel.RegionID); err != nil {
				return err
			}
		}
		return db.DB(txCtx).Create(tunnel).Error
	})
}

// UpdateTunnelFields updates selected tunnel fields while locking any referenced owner region.
func UpdateTunnelFields(ctx context.Context, tunnel *model.Tunnel, fields ...string) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if tunnel.RegionID != nil {
			if err := cpnode.LockRegionForReference(txCtx, tunnel.OwnerUserID, *tunnel.RegionID); err != nil {
				return err
			}
		}
		tx := db.DB(txCtx)
		if len(fields) == 0 {
			return tx.Save(tunnel).Error
		}
		return tx.Model(tunnel).Select(fields).Updates(tunnel).Error
	})
}

// UpdateTunnelColumns applies partial column updates on a tunnel. Empty maps are no-ops.
func UpdateTunnelColumns(ctx context.Context, tunnel *model.Tunnel, changes map[string]any) error {
	if tunnel == nil || len(changes) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(tunnel).Updates(changes).Error
}

// DeleteTunnel removes a tunnel along with its connectors, attachments, and L4 services atomically.
func DeleteTunnel(ctx context.Context, id uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if err := tx.Where("tunnel_id = ?", id).Delete(&model.TunnelAttachment{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tunnel_id = ?", id).Delete(&model.TunnelConnector{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tunnel_id = ?", id).Delete(&model.TunnelService{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Tunnel{}, id).Error
	})
}

// ListTunnelConnectors returns tunnel connectors optionally filtered by tunnelID.
func ListTunnelConnectors(ctx context.Context, tunnelID uint) ([]model.TunnelConnector, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Order("last_seen_at desc, id desc")
	if tunnelID > 0 {
		q = q.Where("tunnel_id = ?", tunnelID)
	}
	var connectors []model.TunnelConnector
	if err := q.Find(&connectors).Error; err != nil {
		return nil, err
	}
	return connectors, nil
}

// GetTunnelConnectorByConnectorID loads one connector by its string connector_id.
func GetTunnelConnectorByConnectorID(ctx context.Context, connectorID string) (*model.TunnelConnector, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var connector model.TunnelConnector
	if err := conn.Where("connector_id = ?", connectorID).First(&connector).Error; err != nil {
		return nil, err
	}
	return &connector, nil
}

// UpsertTunnelConnector inserts or updates a non-revoked connector belonging to the tunnel.
func UpsertTunnelConnector(ctx context.Context, connector *model.TunnelConnector, heartbeat bool) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	columns := []string{"hostname", "os_arch", "public_ip", "version", "engine_version", "contract_version",
		"capabilities_json", "last_seen_at", colUpdatedAt}
	if heartbeat {
		columns = append(columns, "applied_revision", "status", "last_error", "connected_relays_json", "draining")
	}
	result := conn.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "connector_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Eq{Column: clause.Column{Table: connector.TableName(), Name: colTunnelID}, Value: connector.TunnelID},
			clause.Eq{Column: clause.Column{Table: connector.TableName(), Name: "revoked_at"}, Value: nil},
		}},
	}).Create(connector)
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
	return conn.Model(&model.TunnelConnector{}).Where("id = ?", id).Updates(changes).Error
}

// CountActiveTunnelConnectors counts non-revoked connectors seen on or after minSeenAt.
func CountActiveTunnelConnectors(ctx context.Context, tunnelID uint, minSeenAt time.Time, excludeConnectorID string) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	q := conn.Model(&model.TunnelConnector{}).
		Where("tunnel_id = ? AND revoked_at IS NULL AND last_seen_at IS NOT NULL AND last_seen_at >= ?", tunnelID, minSeenAt.UTC())
	if excludeConnectorID != "" {
		q = q.Where("connector_id <> ?", excludeConnectorID)
	}
	var count int64
	err := q.Count(&count).Error
	return count, err
}

// ListTunnelAttachments returns tunnel attachments filtered by optional tunnelID and connectorID.
func ListTunnelAttachments(ctx context.Context, tunnelID uint, connectorID string) ([]model.TunnelAttachment, error) {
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
	var attachments []model.TunnelAttachment
	if err := q.Find(&attachments).Error; err != nil {
		return nil, err
	}
	return attachments, nil
}

// ReconcileConnectorAttachments upserts negotiated attachments and drains deselected edges atomically.
func ReconcileConnectorAttachments(ctx context.Context, connectorID string, desired []model.TunnelAttachment) error {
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
			}).Create(item).Error; err != nil {
				return err
			}
		}

		q := tx.Model(&model.TunnelAttachment{}).Where("connector_id = ? AND state IN ?", connectorID,
			[]string{model.TunnelAttachmentStateConnecting, model.TunnelAttachmentStateActive})
		if len(keepEdgeIDs) > 0 {
			q = q.Where("edge_node_id NOT IN ?", keepEdgeIDs)
		}
		return q.Updates(map[string]any{
			colState:       model.TunnelAttachmentStateDraining,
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
		var existing []model.TunnelAttachment
		q := tx.Where("edge_node_id = ? AND lease_expires_at > ? AND state <> ?", edgeID, now, model.TunnelAttachmentStateStale)
		if err := q.Find(&existing).Error; err != nil {
			return err
		}
		byConnector := make(map[string]model.TunnelAttachment, len(existing))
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
			if nextState == model.TunnelAttachmentStateConnecting || nextState == model.TunnelAttachmentStateStale {
				nextState = model.TunnelAttachmentStateActive
				changed = true
			}
			updates := map[string]any{
				colState:            nextState,
				"active_streams":    max(0, proof.ActiveStreams),
				"relay_verified_at": now,
				colUpdatedAt:        now,
			}
			if err := tx.Model(&model.TunnelAttachment{}).Where("id = ? AND service_name = ?", att.ID, att.ServiceName).Updates(updates).Error; err != nil {
				return err
			}
		}

		for _, att := range existing {
			if _, ok := verifiedConnectors[att.ConnectorID]; ok {
				continue
			}
			if att.State == model.TunnelAttachmentStateActive || att.State == model.TunnelAttachmentStateDraining {
				changed = true
				if err := tx.Model(&model.TunnelAttachment{}).Where("id = ? AND service_name = ? AND state = ?", att.ID, att.ServiceName, att.State).Updates(map[string]any{
					colState:     model.TunnelAttachmentStateStale,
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
	return conn.Where("connector_id = ?", connectorID).Delete(&model.TunnelAttachment{}).Error
}

// ListTunnelServices returns L4 tunnel services optionally filtered by tunnelID.
func ListTunnelServices(ctx context.Context, tunnelID uint) ([]model.TunnelService, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Order("id asc")
	if tunnelID > 0 {
		q = q.Where("tunnel_id = ?", tunnelID)
	}
	var services []model.TunnelService
	if err := q.Find(&services).Error; err != nil {
		return nil, err
	}
	return services, nil
}

// GetTunnelServiceByID loads a single tunnel L4 service by primary key.
func GetTunnelServiceByID(ctx context.Context, id uint) (*model.TunnelService, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var service model.TunnelService
	if err := conn.First(&service, id).Error; err != nil {
		return nil, err
	}
	return &service, nil
}

// CreateTunnelService inserts a new tunnel L4 service.
func CreateTunnelService(ctx context.Context, service *model.TunnelService) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(service).Error
}

// UpdateTunnelServiceFields updates selected fields of an L4 tunnel service.
func UpdateTunnelServiceFields(ctx context.Context, service *model.TunnelService, fields ...string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if len(fields) == 0 {
		return conn.Save(service).Error
	}
	return conn.Model(service).Select(fields).Updates(service).Error
}

// DeleteTunnelService deletes an L4 tunnel service by ID.
func DeleteTunnelService(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&model.TunnelService{}, id).Error
}
