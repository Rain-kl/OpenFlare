// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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
