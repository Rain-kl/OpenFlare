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
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	colRelayID    = "relay_id"
	colRelayRTTMs = "rtt_ms"
)

// ComputeEdgeSession joins an attachment with its Edge identity and executor token.
type ComputeEdgeSession struct {
	model.ComputeEdgeAttachment
	EdgeNodePublicID string
	NodeToken        string `json:"-"`
}

// ReplaceComputeEdgeAttachments upserts negotiated Relay leases for a Compute node and removes deselected ones.
func ReplaceComputeEdgeAttachments(ctx context.Context, computeNodeID uint, attachments []model.ComputeEdgeAttachment) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	tx := conn.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer tx.Rollback()

	keepEdges := make([]uint, 0, len(attachments))
	for i := range attachments {
		item := attachments[i]
		keepEdges = append(keepEdges, item.EdgeNodeID)
		var existing model.ComputeEdgeAttachment
		err := tx.Where("compute_node_id = ? AND edge_node_id = ?", computeNodeID, item.EdgeNodeID).Take(&existing).Error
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
	if len(keepEdges) > 0 {
		del = del.Where("edge_node_id NOT IN ?", keepEdges)
	}
	if err := del.Delete(&model.ComputeEdgeAttachment{}).Error; err != nil {
		return err
	}
	return tx.Commit().Error
}

// ListComputeEdgeAttachments reads current attachments for an owner. An explicit Edge id includes pending sessions.
func ListComputeEdgeAttachments(ctx context.Context, ownerID uint64, edgeID uint, now, freshSince time.Time) ([]ComputeEdgeSession, error) {
	if ownerID == 0 {
		return nil, nil
	}
	query := computeEdgeSessionQuery(ctx, now).Where("e.owner_user_id = ?", ownerID)
	if edgeID != 0 {
		query = query.Where("e.id = ?", edgeID)
	} else {
		query = query.Where("e.last_seen_at >= ? AND e.tunnel_ingress_live_port = e.tunnel_ingress_port AND a.relay_verified AND a.observed_at >= ?", freshSince, freshSince)
	}
	var items []ComputeEdgeSession
	err := query.Scan(&items).Error
	return items, err
}

// ListComputeEdgeSessions is the operator topology projection across all assigned nodes.
func ListComputeEdgeSessions(ctx context.Context, now time.Time) ([]ComputeEdgeSession, error) {
	var items []ComputeEdgeSession
	err := computeEdgeSessionQuery(ctx, now).Scan(&items).Error
	return items, err
}

func computeEdgeSessionQuery(ctx context.Context, now time.Time) *gorm.DB {
	return db.DB(db.WithPrimaryReads(ctx)).Table("of_compute_edge_attachments AS a").
		Select("a.*, n.access_token AS node_token, e.node_id AS edge_node_public_id").
		Joins("JOIN of_nodes AS n ON n.id = a.compute_node_id AND n.node_type = ? AND n.quarantined_at IS NULL", model.OpenFlareComputeNodeType).
		Joins("JOIN of_nodes AS e ON a.edge_node_id = e.id AND e.owner_user_id = n.owner_user_id AND e.node_type = 'edge_node' AND e.engine = 'pingora' AND e.quarantined_at IS NULL").
		Where("e.owner_user_id <> 0 AND e.tunnel_ingress_port > 0 AND a.lease_expires_at > ?", now).
		Order("a.compute_node_id, a.rtt_ms, a.edge_node_id")
}

// ClearComputeEdgeAttachments deletes the Relay leases for a Compute node.
func ClearComputeEdgeAttachments(ctx context.Context, computeNodeID uint) ([]uint, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var edgeIDs []uint
	if err := conn.Session(&gorm.Session{}).Model(&model.ComputeEdgeAttachment{}).
		Where("compute_node_id = ?", computeNodeID).
		Pluck("edge_node_id", &edgeIDs).Error; err != nil {
		return nil, err
	}
	if len(edgeIDs) == 0 {
		return nil, nil
	}
	if err := conn.Where("compute_node_id = ?", computeNodeID).Delete(&model.ComputeEdgeAttachment{}).Error; err != nil {
		return nil, err
	}
	return edgeIDs, nil
}

// ListComputeEdgeAttachmentsForNode lists current Relay attachments owned by a Compute node.
func ListComputeEdgeAttachmentsForNode(ctx context.Context, computeNodeID uint) ([]model.ComputeEdgeAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var items []model.ComputeEdgeAttachment
	err := conn.Where("compute_node_id = ?", computeNodeID).Order("rtt_ms ASC, edge_node_id ASC").Find(&items).Error
	return items, err
}

// UpdateComputeHeartbeatEdgeStates records Compute's own observed state for its connected Relays.
func UpdateComputeHeartbeatEdgeStates(ctx context.Context, computeNodeID uint, now time.Time, rttByRelay map[uint]int64, activeStreamsByRelay map[uint]int64, errorsByRelay map[uint]string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	var rows []model.ComputeEdgeAttachment
	if err := conn.Session(&gorm.Session{}).Where("compute_node_id = ?", computeNodeID).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		rtt, connected := rttByRelay[row.EdgeNodeID]
		lastErr := strings.TrimSpace(errorsByRelay[row.EdgeNodeID])
		updates := map[string]any{
			"compute_verified": connected,
			colLastError:       lastErr,
		}
		if connected {
			updates[colRelayRTTMs] = rtt
			updates["active_streams"] = activeStreamsByRelay[row.EdgeNodeID]
			updates["observed_at"] = now
		}
		if err := conn.Session(&gorm.Session{}).Model(&row).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

// UpdateEdgeHeartbeatComputeStates marks Compute Noise attachments observed alive in Relay heartbeats.
func UpdateEdgeHeartbeatComputeStates(ctx context.Context, edgeID uint, now time.Time, verified map[string]struct{ RTTMs, ActiveStreams int64 }) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, errors.New(errDatabaseNotInitialized)
	}
	var rows []model.ComputeEdgeAttachment
	if err := conn.Session(&gorm.Session{}).Where("edge_node_id = ? AND lease_expires_at > ?", edgeID, now).Find(&rows).Error; err != nil {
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
