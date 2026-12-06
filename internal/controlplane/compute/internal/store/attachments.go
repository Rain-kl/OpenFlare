// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

// ReplaceEdgeAttachments upserts negotiated Edge leases for computeNodeID and deletes deselected ones.
func ReplaceEdgeAttachments(ctx context.Context, computeNodeID uint, attachments []EdgeAttachmentRow) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		conn := db.DB(txCtx)
		keepEdges := make([]uint, 0, len(attachments))
		for i := range attachments {
			item := attachments[i]
			keepEdges = append(keepEdges, item.EdgeNodeID)
			var existing EdgeAttachmentRow
			err := conn.Where("compute_node_id = ? AND edge_node_id = ?", computeNodeID, item.EdgeNodeID).Take(&existing).Error
			if err == nil {
				changes := map[string]any{
					"service_name":     item.ServiceName,
					"transport":        item.Transport,
					"session_token":    item.SessionToken,
					"rtt_ms":           item.RTTMs,
					"lease_expires_at": item.LeaseExpiresAt,
					"last_error":       "",
				}
				if existing.SessionToken != item.SessionToken {
					changes["relay_verified"] = false
					changes["compute_verified"] = false
					changes["observed_at"] = nil
				}
				if err := conn.Model(&existing).Updates(changes).Error; err != nil {
					return err
				}
				continue
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err := conn.Create(&item).Error; err != nil {
				return err
			}
		}

		del := conn.Where("compute_node_id = ?", computeNodeID)
		if len(keepEdges) > 0 {
			del = del.Where("edge_node_id NOT IN ?", keepEdges)
		}
		return del.Delete(&EdgeAttachmentRow{}).Error
	})
}

// ClearEdgeAttachments deletes all Edge attachment leases for computeNodeID and returns cleared edge IDs.
func ClearEdgeAttachments(ctx context.Context, computeNodeID uint) ([]uint, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var edgeIDs []uint
	if err := conn.Session(&gorm.Session{}).Model(&EdgeAttachmentRow{}).
		Where("compute_node_id = ?", computeNodeID).
		Pluck("edge_node_id", &edgeIDs).Error; err != nil {
		return nil, err
	}
	if len(edgeIDs) == 0 {
		return nil, nil
	}
	if err := conn.Where("compute_node_id = ?", computeNodeID).Delete(&EdgeAttachmentRow{}).Error; err != nil {
		return nil, err
	}
	return edgeIDs, nil
}

// ListEdgeAttachmentsForNode returns current attachment leases owned by computeNodeID.
func ListEdgeAttachmentsForNode(ctx context.Context, computeNodeID uint) ([]EdgeAttachmentRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var items []EdgeAttachmentRow
	err := conn.Where("compute_node_id = ?", computeNodeID).Order("rtt_ms ASC, edge_node_id ASC").Find(&items).Error
	return items, err
}

// ListActiveEdgeAttachments loads non-expired Compute Edge attachments matching optional Edge and freshness filters.
func ListActiveEdgeAttachments(ctx context.Context, now time.Time, edgeID uint, freshSince time.Time, verifiedOnly bool) ([]EdgeAttachmentRow, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := conn.Where("lease_expires_at > ?", now)
	if edgeID != 0 {
		query = query.Where("edge_node_id = ?", edgeID)
	} else if verifiedOnly {
		query = query.Where("relay_verified = ? AND observed_at >= ?", true, freshSince)
	}
	var rows []EdgeAttachmentRow
	err := query.Order("compute_node_id, rtt_ms, edge_node_id").Find(&rows).Error
	return rows, err
}

// UpdateComputeHeartbeatEdgeStates records Compute's observed connection state for its attached Edges.
func UpdateComputeHeartbeatEdgeStates(ctx context.Context, computeNodeID uint, now time.Time, rttByRelay, activeStreamsByRelay map[uint]int64, errorsByRelay map[uint]string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	var rows []EdgeAttachmentRow
	if err := conn.Session(&gorm.Session{}).Where("compute_node_id = ?", computeNodeID).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		rtt, connected := rttByRelay[row.EdgeNodeID]
		lastErr := strings.TrimSpace(errorsByRelay[row.EdgeNodeID])
		updates := map[string]any{
			"compute_verified": connected,
			"last_error":       lastErr,
		}
		if connected {
			updates["rtt_ms"] = rtt
			updates["active_streams"] = activeStreamsByRelay[row.EdgeNodeID]
			updates["observed_at"] = now
		}
		if err := conn.Session(&gorm.Session{}).Model(&row).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

// UpdateEdgeHeartbeatComputeStates records Edge-verified Compute Noise attachment proofs.
func UpdateEdgeHeartbeatComputeStates(ctx context.Context, edgeID uint, now time.Time, verified map[string]struct{ RTTMs, ActiveStreams int64 }) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	var rows []EdgeAttachmentRow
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
				updates["rtt_ms"] = sample.RTTMs
			}
			updates["active_streams"] = sample.ActiveStreams
			updates["observed_at"] = now
			updates["last_error"] = ""
		}
		if err := conn.Session(&gorm.Session{}).Model(&row).Updates(updates).Error; err != nil {
			return false, err
		}
	}
	return changed, nil
}
