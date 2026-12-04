// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"time"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	"github.com/Rain-kl/OpenFlare/internal/model"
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

// PingoraConfigResponse is the dedicated configuration contract for Pingora nodes.
type PingoraConfigResponse struct {
	Version         string    `json:"version"`
	Checksum        string    `json:"checksum"`
	Engine          string    `json:"engine"`
	ReleaseSequence int64     `json:"release_sequence"`
	PayloadJSON     string    `json:"payload_json"`
	PayloadChecksum string    `json:"payload_checksum"`
	CreatedAt       time.Time `json:"created_at"`
}

// HeartbeatResponse is the heartbeat handler result.
type HeartbeatResponse struct {
	Config          *protocol.ConfigManifest             `json:"config"`
	Node            *model.OpenFlareNode                 `json:"node"`
	AgentSettings   *protocol.AgentSettings              `json:"agent_settings"`
	ComputeReleases *[]cpcompute.Release              `json:"compute_releases,omitempty"`
	ComputeRoutes   *[]protocol.ComputeRemoteRoute       `json:"compute_routes,omitempty"`
	ComputeProbes   *[]protocol.ComputeConnectivityProbe `json:"compute_probes,omitempty"`
}
