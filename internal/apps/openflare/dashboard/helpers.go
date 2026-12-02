// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package dashboard provides helper utilities for dashboard API handlers.
package dashboard

import (
	"time"

	ofws "github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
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

func computeNodeStatus(node *model.OpenFlareNode) string {
	if node == nil {
		return nodeStatusOffline
	}
	if node.LastSeenAt == nil || node.LastSeenAt.IsZero() {
		return nodeStatusPending
	}
	// 默认离线阈值 60 秒（与 node_offline_threshold 默认一致）
	threshold := 60 * time.Second
	if time.Since(*node.LastSeenAt) > threshold {
		return nodeStatusOffline
	}
	return nodeStatusOnline
}

func nodeViewLastSeenAt(node *model.OpenFlareNode) any {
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
