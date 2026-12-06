// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package dashboard provides helper utilities for dashboard API handlers.
package dashboard

import (
	"time"

	ofws "github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
)

const (
	nodeStatusOnline  = "online"
	nodeStatusOffline = "offline"
	nodeStatusPending = "pending"

	dashboardDistributionLimit       = 8
	dashboardCountryLatencyLimit     = 250
	dashboardOverviewSnapshotLimit   = 500
	highCPUUsagePercentThreshold     = 80
	highMemoryUsagePercentThreshold  = 85
	highStorageUsagePercentThreshold = 85
)

func computeNodeStatus(node *cpnode.OpenFlareNode) string {
	if node == nil {
		return nodeStatusOffline
	}
	if node.LastSeenAt == nil || node.LastSeenAt.IsZero() {
		return nodeStatusPending
	}
	if time.Since(*node.LastSeenAt) > cpnode.OpenFlareNodeHeartbeatTimeout {
		return nodeStatusOffline
	}
	return nodeStatusOnline
}

func nodeViewLastSeenAt(node *cpnode.OpenFlareNode) any {
	if node == nil {
		return time.Time{}
	}
	if ofws.IsAgentConnected(node.NodeID) {
		return ofws.AgentWSConnectedLastSeenValue
	}
	if node.LastSeenAt == nil {
		return time.Time{}
	}
	return *node.LastSeenAt
}
