// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"gorm.io/gorm"
)

// NodeHealthEvent identifies a currently active alert without diagnostic payloads.
type NodeHealthEvent struct {
	Type          string    `json:"type"`
	Severity      string    `json:"severity"`
	LastTriggered time.Time `json:"last_triggered_at"`
}

// NodeHealthSummary separates connectivity, reported runtime health, and snapshot sync.
type NodeHealthSummary struct {
	Node          NodeSummary       `json:"node"`
	RuntimeHealth string            `json:"runtime_health"`
	ConfigSync    string            `json:"config_sync"`
	ActiveEvents  []NodeHealthEvent `json:"active_events"`
}

func nodeHealthForViews(ctx context.Context, operation string, views []*node.View) ([]NodeHealthSummary, *operationError) {
	nodeIDs := make([]string, 0, len(views))
	hasEdge := false
	for _, view := range views {
		if view.NodeID != "" {
			nodeIDs = append(nodeIDs, view.NodeID)
		}
		hasEdge = hasEdge || view.NodeType == edgeNodeType
	}
	var desiredVersion string
	if hasEdge {
		active, err := publication.ActiveSiteMetadata(ctx)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, operationFailed(ctx, operation, err)
		}
		if err == nil {
			desiredVersion = active.Version
		}
	}
	events, err := cpobs.ListActiveHealthEventsByNodeIDs(ctx, nodeIDs)
	if err != nil {
		return nil, operationFailed(ctx, operation, err)
	}
	byNode := observability.ActiveHealthEventsByNode(events)
	reports := make([]NodeHealthSummary, 0, len(views))
	for _, view := range views {
		entry := NodeHealthSummary{
			Node: summarizeNode(view), RuntimeHealth: view.OpenrestyStatus,
			ConfigSync: "not_applicable", ActiveEvents: make([]NodeHealthEvent, 0, len(byNode[view.NodeID])),
		}
		if view.NodeType == edgeNodeType {
			entry.Node.DesiredVersion = desiredVersion
			entry.ConfigSync = siteConfigSync(view.CurrentVersion, desiredVersion)
		}
		for _, event := range byNode[view.NodeID] {
			entry.ActiveEvents = append(entry.ActiveEvents, NodeHealthEvent{Type: event.EventType, Severity: event.Severity, LastTriggered: event.LastTriggeredAt})
		}
		reports = append(reports, entry)
	}
	return reports, nil
}

func siteConfigSync(current, desired string) string {
	switch {
	case desired == "":
		return "no_target"
	case current == "":
		return "not_reported"
	case current == desired:
		return "synced"
	default:
		return "out_of_sync"
	}
}
