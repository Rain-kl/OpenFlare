// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	nodeStatusOnline  = "online"
	applyResultOK     = "success"
	applyResultWarn   = "warning"
	applyResultFailed = "failed"
)

// HeartbeatResponse is the heartbeat handler result.
type HeartbeatResponse struct {
	ServerBuildTime   string                               `json:"server_build_time,omitempty"`
	ServerVersion     string                               `json:"server_version"`
	SchemaVersion     int                                  `json:"schema_version"`
	AccessDetailScope string                               `json:"access_detail_scope,omitempty"` // security_v1 permits filtered security attachments for at most 30 seconds; absent revokes.
	AccessLogReceipts []string                             `json:"access_log_receipts,omitempty"`
	RetryHealthEvents bool                                 `json:"retry_health_events,omitempty"`
	Config            *protocol.ConfigManifest             `json:"config"`
	AgentSettings     *protocol.AgentSettings              `json:"agent_settings"`
	ComputeReleases   *[]cpcompute.Release                 `json:"compute_releases,omitempty"`
	ComputeRoutes     *[]protocol.ComputeRemoteRoute       `json:"compute_routes,omitempty"`
	ComputeProbes     *[]protocol.ComputeConnectivityProbe `json:"compute_probes,omitempty"`
}
