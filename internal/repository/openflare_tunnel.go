// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	colEdgeNodeID = "edge_node_id"
	colRelayRTTMs = "rtt_ms"
)

// ListTunnels returns all logical tunnels ordered by id desc.
func ListTunnels(ctx context.Context) ([]model.Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var tunnels []model.Tunnel
	if err := conn.Order("id desc").Find(&tunnels).Error; err != nil {
		return nil, err
	}
	return tunnels, nil
}

// GetTunnelByID returns a tunnel by primary key.
func GetTunnelByID(ctx context.Context, id uint) (*model.Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var tunnel model.Tunnel
	if err := conn.First(&tunnel, id).Error; err != nil {
		return nil, err
	}
	return &tunnel, nil
}

// GetTunnelByTunnelID returns a tunnel by tunnel_id.
func GetTunnelByTunnelID(ctx context.Context, tunnelID string) (*model.Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var tunnel model.Tunnel
	if err := conn.Where("tunnel_id = ?", tunnelID).First(&tunnel).Error; err != nil {
		return nil, err
	}
	return &tunnel, nil
}

// GetTunnelByAccessToken returns a tunnel by access_token.
func GetTunnelByAccessToken(ctx context.Context, token string) (*model.Tunnel, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var tunnel model.Tunnel
	if err := conn.Where("access_token = ?", token).First(&tunnel).Error; err != nil {
		return nil, err
	}
	return &tunnel, nil
}

// CreateTunnel inserts a new logical tunnel.
func CreateTunnel(ctx context.Context, tunnel *model.Tunnel) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		if tunnel.RegionID != nil {
			if err := LockNodeRegionForReferenceTx(tx, tunnel.OwnerUserID, *tunnel.RegionID); err != nil {
				return err
			}
		}
		return tx.Create(tunnel).Error
	})
}

// UpdateTunnelFields updates selected fields of a tunnel.
func UpdateTunnelFields(ctx context.Context, tunnel *model.Tunnel, fields ...string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		if tunnel.RegionID != nil {
			if err := LockNodeRegionForReferenceTx(tx, tunnel.OwnerUserID, *tunnel.RegionID); err != nil {
				return err
			}
		}
		if len(fields) == 0 {
			return tx.Save(tunnel).Error
		}
		return tx.Model(tunnel).Select(fields).Updates(tunnel).Error
	})
}

// UpdateTunnelColumns updates tunnel columns from a map.
func UpdateTunnelColumns(ctx context.Context, tunnel *model.Tunnel, changes map[string]any) error {
	if tunnel == nil || len(changes) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Model(tunnel).Updates(changes).Error
}

// IncrementTunnelConfigRevision bumps config_revision atomically so connectors pull updated ingress rules.
func IncrementTunnelConfigRevision(ctx context.Context, tunnelID uint) error {
	if tunnelID == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Model(&model.Tunnel{}).
		Where("id = ?", tunnelID).
		UpdateColumn("config_revision", gorm.Expr("config_revision + 1")).Error
}

// CountProxyRoutesByTunnelID counts proxy routes referencing a tunnel.
func CountProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, errors.New(errDatabaseNotInitialized)
	}
	var count int64
	err := conn.Model(&model.ProxyRoute{}).
		Where("upstream_type = ? AND tunnel_id = ?", "tunnel", tunnelID).
		Count(&count).Error
	return count, err
}

// DeleteTunnel deletes a tunnel, its connectors, attachments, and L4 services in one transaction.
func DeleteTunnel(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Transaction(func(tx *gorm.DB) error {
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

// ListTunnelConnectors returns all connectors (optionally filtered by tunnelID when > 0).
func ListTunnelConnectors(ctx context.Context, tunnelID uint) ([]model.TunnelConnector, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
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

// GetTunnelConnectorByID returns a connector by primary key.
func GetTunnelConnectorByID(ctx context.Context, id uint) (*model.TunnelConnector, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var connector model.TunnelConnector
	if err := conn.First(&connector, id).Error; err != nil {
		return nil, err
	}
	return &connector, nil
}

// GetTunnelConnectorByConnectorID returns a connector by connector_id.
func GetTunnelConnectorByConnectorID(ctx context.Context, connectorID string) (*model.TunnelConnector, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var connector model.TunnelConnector
	if err := conn.Where("connector_id = ?", connectorID).First(&connector).Error; err != nil {
		return nil, err
	}
	return &connector, nil
}

// UpsertTunnelConnector inserts or updates a connector record by connector_id.
func UpsertTunnelConnector(ctx context.Context, connector *model.TunnelConnector, heartbeat bool) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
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

// UpdateTunnelConnectorColumns updates connector columns by ID.
func UpdateTunnelConnectorColumns(ctx context.Context, id uint, changes map[string]any) error {
	if len(changes) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Model(&model.TunnelConnector{}).Where("id = ?", id).Updates(changes).Error
}

// CountActiveTunnelConnectors counts non-revoked connectors seen after minSeenAt for a tunnel.
func CountActiveTunnelConnectors(ctx context.Context, tunnelID uint, minSeenAt time.Time, excludeConnectorID string) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, errors.New(errDatabaseNotInitialized)
	}
	q := conn.Model(&model.TunnelConnector{}).
		Where("tunnel_id = ? AND revoked_at IS NULL AND last_seen_at IS NOT NULL AND last_seen_at >= ?", tunnelID, minSeenAt)
	if excludeConnectorID != "" {
		q = q.Where("connector_id <> ?", excludeConnectorID)
	}
	var count int64
	err := q.Count(&count).Error
	return count, err
}

// ListTunnelAttachments returns attachments filtered by optional tunnelID or connectorID.
func ListTunnelAttachments(ctx context.Context, tunnelID uint, connectorID string) ([]model.TunnelAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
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

// ListActiveVerifiedAttachments returns relay-verified attachments whose lease has not expired.
func ListActiveVerifiedAttachments(ctx context.Context, now time.Time) ([]model.TunnelAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var attachments []model.TunnelAttachment
	if err := conn.
		Where("state IN ? AND lease_expires_at IS NOT NULL AND lease_expires_at > ?",
			[]string{model.TunnelAttachmentStateActive, model.TunnelAttachmentStateDraining},
			now,
		).
		Order("tunnel_id asc, rtt_ms asc, id asc").
		Find(&attachments).Error; err != nil {
		return nil, err
	}
	return attachments, nil
}

// ReconcileConnectorAttachments upserts negotiated attachments for a connector and marks deselected ones draining.
func ReconcileConnectorAttachments(ctx context.Context, connectorID string, desired []model.TunnelAttachment) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Transaction(func(tx *gorm.DB) error {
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

// ReconcileEdgeTunnelAttachments changes only the authenticated Edge's attachments.
func ReconcileEdgeTunnelAttachments(ctx context.Context, edgeID uint, proofs []VerifiedAttachmentProof, now time.Time) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, errors.New(errDatabaseNotInitialized)
	}
	changed := false
	err := conn.Transaction(func(tx *gorm.DB) error {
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

// DeleteTunnelAttachmentsByConnector removes all attachments belonging to a connector.
func DeleteTunnelAttachmentsByConnector(ctx context.Context, connectorID string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Where("connector_id = ?", connectorID).Delete(&model.TunnelAttachment{}).Error
}

// DeleteTunnelAttachmentsByTunnel removes all attachments belonging to a tunnel.
func DeleteTunnelAttachmentsByTunnel(ctx context.Context, tunnelID uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Where("tunnel_id = ?", tunnelID).Delete(&model.TunnelAttachment{}).Error
}

// ListTunnelServices returns L4 services filtered by optional tunnelID.
func ListTunnelServices(ctx context.Context, tunnelID uint) ([]model.TunnelService, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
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

// GetTunnelServiceByID returns a tunnel L4 service by ID.
func GetTunnelServiceByID(ctx context.Context, id uint) (*model.TunnelService, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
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
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Create(service).Error
}

// UpdateTunnelServiceFields updates selected fields of a tunnel L4 service.
func UpdateTunnelServiceFields(ctx context.Context, service *model.TunnelService, fields ...string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	if len(fields) == 0 {
		return conn.Save(service).Error
	}
	return conn.Model(service).Select(fields).Updates(service).Error
}

// DeleteTunnelService deletes a tunnel L4 service by ID.
func DeleteTunnelService(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Delete(&model.TunnelService{}, id).Error
}
