// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
)

// Tunnel wire protocol constants and headers shared across control plane, connector, and Edge.
const (
	TunnelContractVersion = 1

	HeaderTunnelToken = "X-Tunnel-Token" //nolint:gosec // HTTP header name, not a credential
	HeaderConnectorID = "X-Connector-ID"

	ComputeIngressService = "compute_ingress"

	TunnelWSMessageTypeConfigChanged = "config_changed"
	TunnelWSMessageTypeForceSync     = "force_sync"
	TunnelWSMessageTypeRevoked       = "revoked"
)

// TunnelUpdateSettings controls binary self-update policy for openflared.
type TunnelUpdateSettings struct {
	Repo       string `json:"repo"`
	AutoUpdate bool   `json:"auto_update"`
	Channel    string `json:"channel,omitempty"`
	Tag        string `json:"tag,omitempty"`
}

// RelayVerifiedAttachment reports a relay-verified live connector session inside Rathole.
type RelayVerifiedAttachment struct {
	ConnectorID   string `json:"connector_id"`
	ServiceName   string `json:"service_name"`
	RTTMs         int    `json:"rtt_ms"`
	ActiveStreams int    `json:"active_streams"`
}

// TunnelIngressCapability identifies an Edge with the single-port Tunnel runtime.
const TunnelIngressCapability = "tunnel-ingress-v1"

// EdgeAttachmentTargetBase keeps Edge and legacy Relay IDs distinct on the connector wire.
const EdgeAttachmentTargetBase = 1 << 31

// TunnelIngressProbeCapability advertises explicit probe frame support on the Edge Noise listener.
const TunnelIngressProbeCapability = "tunnel-ingress-probe-v1"

// TunnelIngressReport carries listener and lease proofs from an authenticated Edge.
type TunnelIngressReport struct {
	ComputeSupported    bool                      `json:"compute_supported,omitempty"`
	ProbeSupported      bool                      `json:"probe_supported,omitempty"`
	Port                uint16                    `json:"port"`
	VerifiedAttachments []RelayVerifiedAttachment `json:"verified_attachments"`
}

// TunnelIngressConfig supplies only the services authorized for one Edge.
type TunnelIngressConfig struct {
	Port            uint16             `json:"port"`
	NoisePrivateKey string             `json:"noise_private_key"`
	NoisePublicKey  string             `json:"noise_public_key"`
	Services        []RelayServiceSpec `json:"services"`
}

// RelayServiceSpec defines one authorized Rathole server service and its L7 gateway or L4 forwarding role.
type RelayServiceSpec struct {
	ServiceName    string `json:"service_name"`
	ServiceType    string `json:"service_type"`
	TunnelID       uint   `json:"tunnel_id,omitempty"`
	TunnelPublicID string `json:"tunnel_public_id,omitempty"`
	ComputeNodeID  uint   `json:"compute_node_id,omitempty"`
	ConnectorID    string `json:"connector_id,omitempty"`
	Token          string `json:"token"`
	Transport      string `json:"transport"`
	ListenPort     int    `json:"listen_port,omitempty"`
	State          string `json:"state"`
	ComputeCallKey string `json:"compute_call_key,omitempty"`
}

// TunnelConnectedRelayReport reports one relay attachment from an openflared connector replica.
type TunnelConnectedRelayReport struct {
	RelayID       uint   `json:"relay_id"`
	RelayPublicID string `json:"relay_public_id,omitempty"`
	ServiceName   string `json:"service_name"`
	Transport     string `json:"transport"`
	State         string `json:"state"`
	RTTMs         int    `json:"rtt_ms"`
	ActiveStreams int    `json:"active_streams"`
}

// TunnelConnectorHeartbeatPayload reports openflared replica health and connected relay states.
type TunnelConnectorHeartbeatPayload struct {
	ConnectorID      string                       `json:"connector_id"`
	Hostname         string                       `json:"hostname,omitempty"`
	OSArch           string                       `json:"os_arch,omitempty"`
	PublicIP         string                       `json:"public_ip,omitempty"`
	Version          string                       `json:"version"`
	EngineVersion    string                       `json:"engine_version,omitempty"`
	ContractVersion  int                          `json:"contract_version,omitempty"`
	Capabilities     []string                     `json:"capabilities,omitempty"`
	AppliedRevision  int64                        `json:"applied_revision"`
	Draining         bool                         `json:"draining,omitempty"`
	LastError        string                       `json:"last_error,omitempty"`
	AppliedUpdateTag string                       `json:"applied_update_tag,omitempty"`
	ConnectedRelays  []TunnelConnectedRelayReport `json:"connected_relays,omitempty"`
}

// TunnelConnectorHeartbeatResponse directs openflared sync, quarantine, revocation, and self-updates.
type TunnelConnectorHeartbeatResponse struct {
	TunnelID          uint                  `json:"tunnel_id"`
	TunnelPublicID    string                `json:"tunnel_public_id"`
	ConnectorID       string                `json:"connector_id"`
	ConfigRevision    int64                 `json:"config_revision"`
	HeartbeatInterval int                   `json:"heartbeat_interval"`
	ForceSync         bool                  `json:"force_sync"`
	Disabled          bool                  `json:"disabled"`
	Quarantined       bool                  `json:"quarantined"`
	QuarantineReason  string                `json:"quarantine_reason,omitempty"`
	Revoked           bool                  `json:"revoked"`
	UpdateSettings    *TunnelUpdateSettings `json:"update_settings,omitempty"`
}

// TunnelRelayCandidate describes an Edge available for connector probing and attachment.
type TunnelRelayCandidate struct {
	ID                  uint     `json:"id"`
	RelayID             string   `json:"relay_id"`
	Name                string   `json:"name"`
	PublicAddr          string   `json:"public_addr"`
	TransportPort       int      `json:"transport_port"`
	SupportedTransports []string `json:"supported_transports"`
	ProbeSupported      bool     `json:"probe_supported,omitempty"`
	NoisePublicKey      string   `json:"noise_public_key"`
	Weight              int      `json:"weight"`
	Draining            bool     `json:"draining"`
}

// TunnelConnectorAttachmentGrant carries a control-plane lease token for connecting to a specific relay.
type TunnelConnectorAttachmentGrant struct {
	RelayID            uint   `json:"relay_id"`
	RelayPublicID      string `json:"relay_public_id,omitempty"`
	ServiceName        string `json:"service_name"`
	SessionToken       string `json:"session_token"`
	Transport          string `json:"transport"`
	State              string `json:"state"`
	LeaseExpiresAtUnix int64  `json:"lease_expires_at_unix"`
}

// TunnelHTTPRouteRule maps a public L7 route onto a private origin target reached via openflared.
type TunnelHTTPRouteRule struct {
	RouteID        uint     `json:"route_id"`
	SiteName       string   `json:"site_name,omitempty"`
	Domains        []string `json:"domains,omitempty"`
	TargetAddr     string   `json:"target_addr"`
	TargetProtocol string   `json:"target_protocol"`
	OriginHost     string   `json:"origin_host,omitempty"`
	OptionsJSON    string   `json:"options_json,omitempty"`
}

// TunnelL4ServiceRule maps a non-HTTP TCP/UDP port on a relay to a private target via openflared.
type TunnelL4ServiceRule struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	ServiceType string `json:"service_type"`
	RelayID     uint   `json:"relay_id"`
	ListenPort  int    `json:"listen_port"`
	TargetAddr  string `json:"target_addr"`
	OptionsJSON string `json:"options_json,omitempty"`
}

// TunnelConnectorConfigResponse returns candidate relays, active attachment grants, CIDR policies, and routes.
type TunnelConnectorConfigResponse struct {
	EdgeIngress        bool                             `json:"edge_ingress,omitempty"`
	TunnelID           uint                             `json:"tunnel_id"`
	TunnelPublicID     string                           `json:"tunnel_public_id"`
	Name               string                           `json:"name"`
	ConfigRevision     int64                            `json:"config_revision"`
	Enabled            bool                             `json:"enabled"`
	PoolID             uint                             `json:"pool_id"`
	HARelayCount       int                              `json:"ha_relay_count"`
	PreferredTransport string                           `json:"preferred_transport"`
	FallbackTransports []string                         `json:"fallback_transports"`
	ClientProxyURL     string                           `json:"client_proxy_url,omitempty"`
	AllowedTargetCIDRs []string                         `json:"allowed_target_cidrs,omitempty"`
	BlockedTargetCIDRs []string                         `json:"blocked_target_cidrs,omitempty"`
	CandidateRelays    []TunnelRelayCandidate           `json:"candidate_relays"`
	Attachments        []TunnelConnectorAttachmentGrant `json:"attachments"`
	Routes             []TunnelHTTPRouteRule            `json:"routes"`
	Services           []TunnelL4ServiceRule            `json:"services,omitempty"`
}

// TunnelDesiredAttachment specifies one relay selected by openflared after local probing.
type TunnelDesiredAttachment struct {
	RelayID   uint   `json:"relay_id"`
	Transport string `json:"transport"`
	RTTMs     int    `json:"rtt_ms"`
}

// TunnelNegotiateAttachmentsRequest submits a connector's selected closest-K relays to receive session grants.
type TunnelNegotiateAttachmentsRequest struct {
	ConnectorID     string                    `json:"connector_id"`
	Hostname        string                    `json:"hostname,omitempty"`
	OSArch          string                    `json:"os_arch,omitempty"`
	PublicIP        string                    `json:"public_ip,omitempty"`
	Version         string                    `json:"version,omitempty"`
	EngineVersion   string                    `json:"engine_version,omitempty"`
	ContractVersion int                       `json:"contract_version,omitempty"`
	Capabilities    []string                  `json:"capabilities,omitempty"`
	Desired         []TunnelDesiredAttachment `json:"desired"`
}

// TunnelNegotiateAttachmentsResponse returns issued Rathole service credentials for requested relays.
type TunnelNegotiateAttachmentsResponse struct {
	TunnelID        uint                             `json:"tunnel_id"`
	ConfigRevision  int64                            `json:"config_revision"`
	LeaseTTLSeconds int                              `json:"lease_ttl_seconds"`
	Attachments     []TunnelConnectorAttachmentGrant `json:"attachments"`
}

// TunnelEdgeRelayEndpoint describes one Edge with a verified attachment for an active tunnel in tunnel-routing.v1.
type TunnelEdgeRelayEndpoint struct {
	MeshTarget       string `json:"mesh_target,omitempty"`
	ValidUntilUnix   int64  `json:"valid_until_unix,omitempty"`
	PrimaryLink      bool   `json:"-"`
	RelayID          uint   `json:"relay_id"`
	RelayPublicID    string `json:"relay_public_id"`
	IsColocated      bool   `json:"is_colocated"`
	Weight           int    `json:"weight"`
	BestRTTMs        int    `json:"best_rtt_ms"`
	ActiveConnectors int    `json:"active_connectors"`
	ActiveStreams    int    `json:"active_streams"`
}

// TunnelEdgeRoutingEntry maps one logical tunnel to its healthy Edge attachments in priority order.
type TunnelEdgeRoutingEntry struct {
	TunnelID           uint                      `json:"tunnel_id"`
	TunnelPublicID     string                    `json:"tunnel_public_id"`
	Enabled            bool                      `json:"enabled"`
	Quarantined        bool                      `json:"quarantined"`
	PreferredTransport string                    `json:"preferred_transport,omitempty"`
	Relays             []TunnelEdgeRelayEndpoint `json:"relays"`
}

// DeriveEdgeTunnelNoiseKeypair deterministically derives an Edge node's X25519 Noise keypair
// from its agent access token.
func DeriveEdgeTunnelNoiseKeypair(accessToken string) (string, string, error) {
	mac := hmac.New(sha256.New, []byte(accessToken))
	_, _ = mac.Write([]byte("openflare/tunnel-ingress/noise/v1")) // hash.Hash.Write never errors
	key, err := ecdh.X25519().NewPrivateKey(mac.Sum(nil))
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(key.Bytes()), base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

// TunnelRoutingSnapshot is the lightweight control-plane -> edge tunnel-routing.v1 resource payload.
type TunnelRoutingSnapshot struct {
	SchemaVersion   int                      `json:"schema_version"`
	GeneratedAtUnix int64                    `json:"generated_at_unix"`
	Tunnels         []TunnelEdgeRoutingEntry `json:"tunnels"`
}
