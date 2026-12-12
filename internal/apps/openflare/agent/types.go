// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	nodeStatusOnline  = "online"
	applyResultOK     = "success"
	applyResultWarn   = "warning"
	applyResultFailed = "failed"
)

// RegistrationResponseDocs describes both token aliases emitted by the custom JSON marshaler.
// It is used only by Swagger; the runtime contract remains protocol.RegisterNodeResponse.
type RegistrationResponseDocs struct {
	NodeID      string `json:"node_id"`
	AgentToken  string `json:"agent_token"`
	AccessToken string `json:"access_token"`
	Name        string `json:"name"`
}

// HeartbeatResponse is the heartbeat handler result.
type HeartbeatResponse struct {
	AccessDetailScope string                               `json:"access_detail_scope,omitempty"` // security_v1 permits filtered security attachments for at most 30 seconds; absent revokes.
	AccessLogReceipts []string                             `json:"access_log_receipts,omitempty"`
	Config            *protocol.ConfigManifest             `json:"config"`
	Node              *cpnode.OpenFlareNode                `json:"node"`
	AgentSettings     *protocol.AgentSettings              `json:"agent_settings"`
	ComputeReleases   *[]cpcompute.Release                 `json:"compute_releases,omitempty"`
	ComputeRoutes     *[]protocol.ComputeRemoteRoute       `json:"compute_routes,omitempty"`
	ComputeProbes     *[]protocol.ComputeConnectivityProbe `json:"compute_probes,omitempty"`
}
