// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package custom_events

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push"
	"github.com/Rain-kl/OpenFlare/internal/listener"
)

const notificationLevelInfo = "INFO"

var nodeConnectionChanged = push.EventMetadata{
	Key:         "node_connection_changed",
	Name:        "Node connection status changed",
	Description: "An Edge or Compute node comes online or goes offline.",
	DefaultTemplate: push.NotificationMessage{
		Title:   "Node connection status changed",
		Content: "The connection status of node {{node_id}} changed from {{previous_status}} to {{status}} at {{time}}.",
		Level:   notificationLevelInfo,
	},
}

var nodeHealthChanged = push.EventMetadata{
	Key:         "node_health_changed",
	Name:        "Node health status changed",
	Description: "An Edge node reports a change in runtime health.",
	DefaultTemplate: push.NotificationMessage{
		Title:   "Node health status changed",
		Content: "The runtime health of node {{node_id}} changed from {{previous_status}} to {{status}} at {{time}}.",
		Level:   notificationLevelInfo,
	},
}

// Register wires push notification handlers for domain events and registers
// built-in event metadata. Must be called once during application bootstrap
// before push.SyncEvents.
func Register() {
	push.RegisterBuiltInEvent(AdminLogin)
	listener.OnAdminLoggedIn(handleAdminLogin)
	push.RegisterBuiltInEvent(nodeConnectionChanged)
	listener.OnNodeConnectionChanged(func(ctx context.Context, event listener.NodeStatusChange) {
		triggerNodeStatusChange(ctx, nodeConnectionChanged, event)
	})
	push.RegisterBuiltInEvent(nodeHealthChanged)
	listener.OnNodeHealthChanged(func(ctx context.Context, event listener.NodeStatusChange) {
		triggerNodeStatusChange(ctx, nodeHealthChanged, event)
	})
}

func triggerNodeStatusChange(ctx context.Context, meta push.EventMetadata, event listener.NodeStatusChange) {
	push.DefaultTrigger.Trigger(ctx, meta, map[string]any{
		"node_id":         event.NodeID,
		"node_name":       event.NodeName,
		"node_type":       event.NodeType,
		"previous_status": event.PreviousStatus,
		"status":          event.Status,
		"time":            event.OccurredAt.Format(time.DateTime),
	})
}
