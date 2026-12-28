// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

const (
	healthActive   = "active"
	healthResolved = "resolved"
)

// ReportedHealthEvent is the normalized state of one event reported by a node.
type ReportedHealthEvent struct {
	Severity     string
	Message      string
	TriggeredAt  time.Time
	MetadataJSON string
}

// ReconcileHealthEvents updates active events and resolves events absent from the report.
func ReconcileHealthEvents(ctx context.Context, nodeID string, reported map[string]ReportedHealthEvent, reportedAt time.Time) error {
	tx := db.DB(ctx)
	if tx == nil {
		return db.ErrDatabaseNotInitialized
	}
	var activeEvents []*model.OpenFlareHealthEvent
	query := tx.Session(&gorm.Session{}).Where("node_id = ? AND status = ?", nodeID, healthActive)
	if err := query.Find(&activeEvents).Error; err != nil {
		return err
	}

	activeByType := make(map[string]*model.OpenFlareHealthEvent, len(activeEvents))
	for _, event := range activeEvents {
		activeByType[event.EventType] = event
	}

	for eventType, event := range reported {
		if existing, ok := activeByType[eventType]; ok {
			existing.Severity = event.Severity
			existing.Message = event.Message
			existing.LastTriggeredAt = event.TriggeredAt
			existing.ReportedAt = reportedAt
			existing.MetadataJSON = event.MetadataJSON
			existing.ResolvedAt = nil
			if err := tx.Session(&gorm.Session{}).Save(existing).Error; err != nil {
				return err
			}
			continue
		}
		record := &model.OpenFlareHealthEvent{
			NodeID:           nodeID,
			EventType:        eventType,
			Severity:         event.Severity,
			Status:           healthActive,
			Message:          event.Message,
			FirstTriggeredAt: event.TriggeredAt,
			LastTriggeredAt:  event.TriggeredAt,
			ReportedAt:       reportedAt,
			MetadataJSON:     event.MetadataJSON,
		}
		if err := tx.Session(&gorm.Session{}).Create(record).Error; err != nil {
			return err
		}
	}

	for _, existing := range activeEvents {
		if _, ok := reported[existing.EventType]; ok {
			continue
		}
		resolvedAt := reportedAt
		existing.Status = healthResolved
		existing.ReportedAt = reportedAt
		existing.ResolvedAt = &resolvedAt
		if err := tx.Session(&gorm.Session{}).Save(existing).Error; err != nil {
			return err
		}
	}

	return nil
}

// ListActiveHealthEvents returns active health events, optionally filtered to nodeIDs.
func ListActiveHealthEvents(ctx context.Context, nodeIDs []string) ([]*model.OpenFlareHealthEvent, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []*model.OpenFlareHealthEvent
	query := conn.Where("status = ?", healthActive)
	if len(nodeIDs) != 0 {
		query = query.Where("node_id IN ?", nodeIDs)
	}
	if err := query.Order("last_triggered_at desc").Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareHealthEvent{}, nil
		}
		return nil, err
	}
	return rows, nil
}

// ListHealthEvents returns health events for a node ordered newest first.
func ListHealthEvents(ctx context.Context, nodeID string, activeOnly bool, limit int) ([]*model.OpenFlareHealthEvent, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := conn.Model(&model.OpenFlareHealthEvent{}).Where("node_id = ?", nodeID).Order("last_triggered_at desc")
	if activeOnly {
		query = query.Where("status = ?", healthActive)
	}
	if limit > 0 {
		query = query.Limit(limit)
	}
	var rows []*model.OpenFlareHealthEvent
	if err := query.Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareHealthEvent{}, nil
		}
		return nil, err
	}
	return rows, nil
}

// DeleteHealthEventsByNodeID removes all health events recorded for nodeID.
func DeleteHealthEventsByNodeID(ctx context.Context, nodeID string) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	result := conn.Where("node_id = ?", nodeID).Delete(&model.OpenFlareHealthEvent{})
	if result.Error != nil {
		if db.IsMissingTableError(result.Error) {
			return 0, nil
		}
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// DeleteResolvedHealthEventsBefore removes resolved health events settled before cutoff.
func DeleteResolvedHealthEventsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	result := conn.Where(
		"status = ? AND ((resolved_at IS NOT NULL AND resolved_at < ?) OR (resolved_at IS NULL AND reported_at < ?))",
		healthResolved, cutoff, cutoff,
	).Delete(&model.OpenFlareHealthEvent{})
	if result.Error != nil {
		if db.IsMissingTableError(result.Error) {
			return 0, nil
		}
		return 0, result.Error
	}
	return result.RowsAffected, nil
}
