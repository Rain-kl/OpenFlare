// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	authorizedComputeRelay  = "n.compute_connection_mode = ? AND n.compute_relay_pool_id = r.pool_id"
	computeRelayGatewayJoin = "JOIN of_tunnel_relays AS r ON r.id = a.relay_id AND r.quarantined_at IS NULL AND NOT r.draining"
	availableComputeGateway = "a.lease_expires_at > ? AND r.gateway_port > 0 AND (TRIM(r.gateway_addr) <> '' OR TRIM(r.public_addr) <> '')"
	colRelayID              = "relay_id"
	colRelayRTTMs           = "rtt_ms"
)

// VerifiedComputeRelayAttachment joins a live Compute Relay lease with active Relay metadata.
type VerifiedComputeRelayAttachment struct {
	ID              uint
	ComputeNodeID   uint
	RelayID         uint
	RelayPublicID   string
	RelayName       string
	ServiceName     string
	Transport       string
	SessionToken    string `json:"-"`
	RTTMs           int64
	ActiveStreams   int64
	ComputeVerified bool
	RelayVerified   bool
	LastError       string
	LeaseExpiresAt  time.Time
	ObservedAt      *time.Time
	GatewayAddr     string
	GatewayPort     int
	GatewayTLS      bool
	GatewaySecret   string `json:"-"`
	PublicAddr      string
	TransportPort   uint16
	NoisePublicKey  string
	NodeToken       string `json:"-"`
	NodeDirectURL   string
	EdgeNodeID      string
}

// ReplaceComputeRelayAttachments upserts negotiated Relay leases for a Compute node and removes deselected ones.
func ReplaceComputeRelayAttachments(ctx context.Context, computeNodeID uint, attachments []model.ComputeRelayAttachment) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	tx := conn.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer tx.Rollback()

	keepRelays := make([]uint, 0, len(attachments))
	for i := range attachments {
		item := attachments[i]
		keepRelays = append(keepRelays, item.RelayID)
		var existing model.ComputeRelayAttachment
		err := tx.Where("compute_node_id = ? AND relay_id = ?", computeNodeID, item.RelayID).Take(&existing).Error
		if err == nil {
			changes := map[string]any{
				"service_name":     item.ServiceName,
				"transport":        item.Transport,
				"session_token":    item.SessionToken,
				colRelayRTTMs:      item.RTTMs,
				"lease_expires_at": item.LeaseExpiresAt,
				colLastError:       "",
			}
			if existing.SessionToken != item.SessionToken {
				changes["relay_verified"] = false
				changes["compute_verified"] = false
				changes["observed_at"] = nil
			}
			if err := tx.Model(&existing).Updates(changes).Error; err != nil {
				return err
			}
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(&item).Error; err != nil {
			return err
		}
	}

	del := tx.Where("compute_node_id = ?", computeNodeID)
	if len(keepRelays) > 0 {
		del = del.Where("relay_id NOT IN ?", keepRelays)
	}
	if err := del.Delete(&model.ComputeRelayAttachment{}).Error; err != nil {
		return err
	}
	return tx.Commit().Error
}

// ListComputeEdgeAttachments reads sessions on current listeners in the executor's owner scope.
// For runtime configuration edgeID is set. For routing only verified, fresh sessions are returned.
func ListComputeEdgeAttachments(ctx context.Context, ownerID uint64, edgeID uint, now, freshSince time.Time) ([]VerifiedComputeRelayAttachment, error) {
	if ownerID == 0 {
		return nil, nil
	}
	query := db.DB(db.WithPrimaryReads(ctx)).Table("of_compute_relay_attachments AS a").
		Select(`a.compute_node_id, a.relay_id, a.service_name, a.session_token, a.transport, a.rtt_ms,
			a.relay_verified, a.lease_expires_at, n.access_token AS node_token, e.node_id AS edge_node_id`).
		Joins("JOIN of_nodes AS n ON n.id = a.compute_node_id AND n.node_type = ? AND n.quarantined_at IS NULL", model.OpenFlareComputeNodeType).
		Joins(`JOIN of_nodes AS e ON a.relay_id = e.id + ? AND e.owner_user_id = n.owner_user_id
			AND e.node_type = 'edge_node' AND e.engine = 'pingora' AND e.quarantined_at IS NULL`, protocol.EdgeAttachmentTargetBase).
		Where("e.owner_user_id = ? AND e.tunnel_ingress_port > 0 AND a.lease_expires_at > ?", ownerID, now)
	if edgeID != 0 {
		query = query.Where("e.id = ?", edgeID)
	} else {
		query = query.Where(`e.last_seen_at >= ? AND e.tunnel_ingress_live_port = e.tunnel_ingress_port
			AND a.relay_verified AND a.observed_at >= ?`, freshSince, freshSince)
	}
	var items []VerifiedComputeRelayAttachment
	err := query.Order("a.compute_node_id, a.rtt_ms, a.relay_id").Scan(&items).Error
	return items, err
}

// ClearComputeRelayAttachments deletes the Relay leases for a Compute node.
func ClearComputeRelayAttachments(ctx context.Context, computeNodeID uint) ([]uint, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var relayIDs []uint
	if err := conn.Session(&gorm.Session{}).Model(&model.ComputeRelayAttachment{}).
		Where("compute_node_id = ?", computeNodeID).
		Pluck("relay_id", &relayIDs).Error; err != nil {
		return nil, err
	}
	if len(relayIDs) == 0 {
		return nil, nil
	}
	if err := conn.Where("compute_node_id = ?", computeNodeID).Delete(&model.ComputeRelayAttachment{}).Error; err != nil {
		return nil, err
	}
	return relayIDs, nil
}

// ListComputeRelayAttachmentsForNode lists current Relay attachments owned by a Compute node.
func ListComputeRelayAttachmentsForNode(ctx context.Context, computeNodeID uint) ([]model.ComputeRelayAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var items []model.ComputeRelayAttachment
	err := conn.Where("compute_node_id = ?", computeNodeID).Order("rtt_ms ASC, relay_id ASC").Find(&items).Error
	return items, err
}

// ListActiveComputeRelayAttachmentsForRelay lists authorized Compute Noise sessions for a Relay runtime config.
func ListActiveComputeRelayAttachmentsForRelay(ctx context.Context, relayID uint, now time.Time) ([]VerifiedComputeRelayAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var items []VerifiedComputeRelayAttachment
	err := conn.Table("of_compute_relay_attachments AS a").
		Select(`a.id, a.compute_node_id, a.relay_id, a.service_name, a.transport, a.session_token,
			a.rtt_ms, a.active_streams, a.compute_verified, a.relay_verified, a.last_error, a.lease_expires_at, a.observed_at,
			n.access_token AS node_token`).
		Joins("JOIN of_nodes AS n ON n.id = a.compute_node_id AND n.quarantined_at IS NULL").
		Joins("JOIN of_tunnel_relays AS r ON r.id = a.relay_id").
		Where(authorizedComputeRelay, model.ComputePathKindRelay).
		Where("a.relay_id = ? AND a.lease_expires_at > ?", relayID, now).
		Order("a.compute_node_id ASC").
		Scan(&items).Error
	return items, err
}

// ListVerifiedComputeRelayAttachments lists non-expired Compute-to-Relay Noise sessions eligible for Edge routing & probes.
func ListVerifiedComputeRelayAttachments(ctx context.Context, now, minSeenAt time.Time, requireVerified bool) ([]VerifiedComputeRelayAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	query := conn.Table("of_compute_relay_attachments AS a").
		Select(`a.id, a.compute_node_id, a.relay_id, r.relay_id AS relay_public_id, r.name AS relay_name,
			a.service_name, a.transport, a.session_token, a.rtt_ms, a.active_streams,
			a.compute_verified, a.relay_verified, a.last_error, a.lease_expires_at, a.observed_at,
			r.gateway_addr, r.gateway_port, r.gateway_tls, r.gateway_secret, r.public_addr, r.transport_port, r.noise_public_key`).
		Joins(computeRelayGatewayJoin).
		Joins("JOIN of_nodes AS n ON n.id = a.compute_node_id AND n.quarantined_at IS NULL").
		Where(authorizedComputeRelay, model.ComputePathKindRelay).
		Where(availableComputeGateway, now)
	if requireVerified {
		query = query.Where("a.relay_verified = ? AND (a.observed_at IS NULL OR a.observed_at >= ?)", true, minSeenAt)
	}
	var items []VerifiedComputeRelayAttachment
	err := query.Order("a.compute_node_id ASC, a.rtt_ms ASC, a.relay_id ASC").Scan(&items).Error
	return items, err
}

// UpdateComputeHeartbeatRelayStates records Compute's own observed state for its connected Relays.
func UpdateComputeHeartbeatRelayStates(ctx context.Context, computeNodeID uint, now time.Time, rttByRelay map[uint]int64, activeStreamsByRelay map[uint]int64, errorsByRelay map[uint]string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	var rows []model.ComputeRelayAttachment
	if err := conn.Session(&gorm.Session{}).Where("compute_node_id = ?", computeNodeID).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		rtt, connected := rttByRelay[row.RelayID]
		lastErr := strings.TrimSpace(errorsByRelay[row.RelayID])
		updates := map[string]any{
			"compute_verified": connected,
			colLastError:       lastErr,
		}
		if connected {
			updates[colRelayRTTMs] = rtt
			updates["active_streams"] = activeStreamsByRelay[row.RelayID]
			updates["observed_at"] = now
		}
		if err := conn.Session(&gorm.Session{}).Model(&row).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

// UpdateRelayHeartbeatComputeStates marks Compute Noise attachments observed alive in Relay heartbeats.
func UpdateRelayHeartbeatComputeStates(ctx context.Context, relayID uint, now time.Time, verified map[string]struct{ RTTMs, ActiveStreams int64 }) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, errors.New(errDatabaseNotInitialized)
	}
	var rows []model.ComputeRelayAttachment
	if err := conn.Session(&gorm.Session{}).Where("relay_id = ? AND lease_expires_at > ?", relayID, now).Find(&rows).Error; err != nil {
		return false, err
	}
	changed := false
	for _, row := range rows {
		sample, ok := verified[row.ServiceName]
		if row.RelayVerified != ok {
			changed = true
		}
		updates := map[string]any{
			"relay_verified": ok,
		}
		if ok {
			if sample.RTTMs > 0 {
				updates[colRelayRTTMs] = sample.RTTMs
			}
			updates["active_streams"] = sample.ActiveStreams
			updates["observed_at"] = now
			updates[colLastError] = ""
		}
		if err := conn.Session(&gorm.Session{}).Model(&row).Updates(updates).Error; err != nil {
			return false, err
		}
	}
	return changed, nil
}

// UpsertComputePathObservations persists latest real Edge-to-Compute path observations from probes or live calls.
func UpsertComputePathObservations(ctx context.Context, observations []model.ComputePathObservation) error {
	if len(observations) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: colEdgeNodeID},
			{Name: "compute_node_id"},
			{Name: "path_kind"},
			{Name: colRelayID},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"source", "outcome", "diagnostic_code", colRelayRTTMs, "http_code", "detail", "observed_at", "updated_at",
		}),
	}).Create(&observations).Error
}

// ListComputePathObservations returns persisted real Edge-to-Compute path observations newest first.
func ListComputePathObservations(ctx context.Context) ([]model.ComputePathObservation, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var rows []model.ComputePathObservation
	err := conn.Order("observed_at DESC, id DESC").Find(&rows).Error
	return rows, err
}

// ListRecentComputePathObservations reads only the reporting Edge's current routing inputs.
func ListRecentComputePathObservations(ctx context.Context, edgeID uint, since time.Time) ([]model.ComputePathObservation, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var rows []model.ComputePathObservation
	err := conn.Where("edge_node_id = ? AND observed_at >= ?", edgeID, since).Find(&rows).Error
	return rows, err
}
