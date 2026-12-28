// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/observability/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const healthMessageMaxRunes = 4096

// ReconcileHealthEvents reconciles the events in a heartbeat with its prior reported state.
func ReconcileHealthEvents(ctx context.Context, nodeID string, events []protocol.NodeHealthEvent, reportedAt time.Time) error {
	if events == nil {
		return nil
	}
	reported := make(map[string]store.ReportedHealthEvent, len(events))
	for _, event := range events {
		kind := strings.ReplaceAll(strings.TrimSpace(strings.ToLower(event.EventType)), " ", "_")
		if kind == "" {
			continue
		}
		triggeredAtUnix := event.TriggeredAtUnix
		if triggeredAtUnix <= 0 {
			triggeredAtUnix = reportedAt.Unix()
		}
		triggeredAt := timeFromUnix(triggeredAtUnix, reportedAt)
		message := []rune(strings.TrimSpace(event.Message))
		if len(message) > healthMessageMaxRunes {
			message = message[:healthMessageMaxRunes]
		}
		var metadata []byte
		if event.Metadata != nil {
			// The protocol only permits string values in event metadata.
			metadata, _ = json.Marshal(event.Metadata)
		}
		var attemptID string
		switch kind {
		case "update_failed", "update_rolled_back", "update_recovery_failed":
			attemptID = event.Metadata["attempt_id"]
		}
		reported[kind] = store.ReportedHealthEvent{
			AttemptID: attemptID,
			Severity:  normalizeHealthSeverity(event.Severity), Message: string(message),
			TriggeredAt: triggeredAt, MetadataJSON: string(metadata),
		}
	}
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		return store.ReconcileHealthEvents(txCtx, nodeID, reported, reportedAt)
	})
}

func normalizeHealthSeverity(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return "critical"
	case "info":
		return "info"
	default:
		return "warning"
	}
}

func timeFromUnix(unixSeconds int64, fallback time.Time) time.Time {
	if unixSeconds <= 0 {
		return fallback
	}
	return time.Unix(unixSeconds, 0).UTC()
}

// ListActiveHealthEvents returns active health events across all nodes.
func ListActiveHealthEvents(ctx context.Context) ([]*model.OpenFlareHealthEvent, error) {
	return store.ListActiveHealthEvents(ctx, nil)
}

// ListActiveHealthEventsByNodeIDs returns active health events for the requested node IDs.
func ListActiveHealthEventsByNodeIDs(ctx context.Context, nodeIDs []string) ([]*model.OpenFlareHealthEvent, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	return store.ListActiveHealthEvents(ctx, nodeIDs)
}

// ListHealthEvents returns health events for nodeID ordered newest first.
func ListHealthEvents(ctx context.Context, nodeID string, activeOnly bool, limit int) ([]*model.OpenFlareHealthEvent, error) {
	return store.ListHealthEvents(ctx, nodeID, activeOnly, limit)
}

// DeleteHealthEventsByNodeID removes all health events recorded for nodeID.
func DeleteHealthEventsByNodeID(ctx context.Context, nodeID string) (int64, error) {
	return store.DeleteHealthEventsByNodeID(ctx, nodeID)
}

// DeleteResolvedHealthEventsBefore removes resolved health events settled before cutoff.
func DeleteResolvedHealthEventsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return store.DeleteResolvedHealthEventsBefore(ctx, cutoff)
}
