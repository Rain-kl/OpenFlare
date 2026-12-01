// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/websocket"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
)

const (
	defaultRelayTransportPort = 7443
	defaultRelayGatewayPort   = 8443
	defaultRelayWeight        = 100
)

var validTunnelTransports = []string{
	model.TunnelTransportNoise,
	model.TunnelTransportWebSocket,
	model.TunnelTransportTLS,
	model.TunnelTransportTCP,
}

// RelayInput creates or updates a tunnel relay PoP.
type RelayInput struct {
	PoolID              uint           `json:"pool_id"`
	PoolKey             string         `json:"pool_key"`
	Name                string         `json:"name"`
	PublicAddr          string         `json:"public_addr"`
	IPManualOverride    *bool          `json:"ip_manual_override"`
	TransportPort       int            `json:"transport_port"`
	WSPort              int            `json:"ws_port"`
	GatewayAddr         string         `json:"gateway_addr"`
	GatewayPort         int            `json:"gateway_port"`
	GatewayTLS          bool           `json:"gateway_tls"`
	ComputeGatewayURL   *string        `json:"compute_gateway_url"`
	SupportedTransports []string       `json:"supported_transports"`
	GeoName             string         `json:"geo_name"`
	GeoLatitude         *float64       `json:"geo_latitude"`
	GeoLongitude        *float64       `json:"geo_longitude"`
	GeoManualOverride   bool           `json:"geo_manual_override"`
	ZoneTag             string         `json:"zone_tag"`
	ColocatedEdgeNodeID string         `json:"colocated_edge_node_id"`
	Weight              int            `json:"weight"`
	MaxTunnels          int            `json:"max_tunnels"`
	AutoUpdateEnabled   bool           `json:"auto_update_enabled"`
	UpdateChannel       string         `json:"update_channel"`
	UpdateTag           string         `json:"update_tag"`
	Metadata            map[string]any `json:"metadata"`
}

// RelayQuarantineInput isolates a relay PoP with an optional reason.
type RelayQuarantineInput struct {
	Reason string `json:"reason"`
}

// RelayDrainInput toggles graceful draining on a relay PoP.
type RelayDrainInput struct {
	Draining bool `json:"draining"`
}

// RelayBootstrapView exposes the global relay discovery bootstrap token and server deploy hint.
type RelayBootstrapView struct {
	DiscoveryToken string `json:"discovery_token"`
	BootstrapToken string `json:"bootstrap_token"`
	ServerURL      string `json:"server_url"`
	DeployCommand  string `json:"deploy_command"`
}

// RelayDeployView carries single-use or rotated relay credentials and CLI launch command.
type RelayDeployView struct {
	Relay          RelayView `json:"relay"`
	AccessToken    string    `json:"access_token"`
	BootstrapToken string    `json:"bootstrap_token"`
	ServerURL      string    `json:"server_url"`
	DeployCommand  string    `json:"deploy_command"`
}

// RelayView is the console API representation of an openflare-relay PoP.
type RelayView struct {
	ID                  uint           `json:"id"`
	RelayID             string         `json:"relay_id"`
	PoolID              uint           `json:"pool_id"`
	PoolKey             string         `json:"pool_key"`
	Name                string         `json:"name"`
	PublicAddr          string         `json:"public_addr"`
	IPManualOverride    bool           `json:"ip_manual_override"`
	TransportPort       int            `json:"transport_port"`
	WSPort              int            `json:"ws_port"`
	GatewayAddr         string         `json:"gateway_addr"`
	GatewayPort         int            `json:"gateway_port"`
	GatewayTLS          bool           `json:"gateway_tls"`
	ComputeGatewayURL   string         `json:"compute_gateway_url,omitempty"`
	SupportedTransports []string       `json:"supported_transports"`
	NoisePublicKey      string         `json:"noise_public_key"`
	GeoName             string         `json:"geo_name"`
	GeoLatitude         *float64       `json:"geo_latitude"`
	GeoLongitude        *float64       `json:"geo_longitude"`
	GeoManualOverride   bool           `json:"geo_manual_override"`
	ZoneTag             string         `json:"zone_tag"`
	ColocatedEdgeNodeID string         `json:"colocated_edge_node_id"`
	Weight              int            `json:"weight"`
	MaxTunnels          int            `json:"max_tunnels"`
	Draining            bool           `json:"draining"`
	Status              string         `json:"status"`
	EffectiveStatus     string         `json:"effective_status"`
	WSConnected         bool           `json:"ws_connected"`
	RuntimeStatus       string         `json:"runtime_status"`
	ActiveConnectors    int            `json:"active_connectors"`
	ActiveStreams       int            `json:"active_streams"`
	CPUUsagePercent     float64        `json:"cpu_usage_percent"`
	MemoryUsagePercent  float64        `json:"memory_usage_percent"`
	Version             string         `json:"version"`
	EngineVersion       string         `json:"engine_version"`
	ContractVersion     int            `json:"contract_version"`
	Capabilities        []string       `json:"capabilities"`
	AutoUpdateEnabled   bool           `json:"auto_update_enabled"`
	UpdateRequested     bool           `json:"update_requested"`
	UpdateChannel       string         `json:"update_channel"`
	UpdateTag           string         `json:"update_tag"`
	LastSeenAt          *time.Time     `json:"last_seen_at"`
	LastError           string         `json:"last_error"`
	QuarantinedAt       *time.Time     `json:"quarantined_at"`
	QuarantineReason    string         `json:"quarantine_reason"`
	Metadata            map[string]any `json:"metadata"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
}

// ListRelays returns all registered relay PoPs ordered newest first.
func ListRelays(ctx context.Context) ([]RelayView, error) {
	relays, err := repository.ListTunnelRelays(ctx)
	if err != nil {
		return nil, err
	}
	poolKeys := loadPoolKeyMap(ctx)
	offlineWindow := resolveRelayOfflineWindow(ctx)
	now := time.Now().UTC()

	views := make([]RelayView, 0, len(relays))
	for i := range relays {
		views = append(views, buildRelayView(ctx, &relays[i], poolKeys[relays[i].PoolID], now, offlineWindow))
	}
	return views, nil
}

// GetRelay returns one relay PoP view by primary ID.
func GetRelay(ctx context.Context, id uint) (*RelayView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return &view, nil
}

// GetRelayDeploy returns deployment command and credentials for a relay PoP.
func GetRelayDeploy(ctx context.Context, id uint) (*RelayDeployView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return buildRelayDeployView(ctx, relay, view, poolKeys[relay.PoolID]), nil
}

// CreateRelay provisions a relay PoP with generated credentials and Noise X25519 keys.
func CreateRelay(ctx context.Context, input RelayInput) (*RelayDeployView, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, newValidationError(errRelayNameRequired)
	}
	publicAddr := strings.TrimSpace(input.PublicAddr)
	if publicAddr == "" {
		return nil, newValidationError(errRelayPublicAddrRequired)
	}
	computeGatewayURL, err := normalizeComputeGatewayURL(input.ComputeGatewayURL, "")
	if err != nil {
		return nil, err
	}
	poolID, err := resolvePoolIDForMutation(ctx, input.PoolID, input.PoolKey)
	if err != nil {
		return nil, err
	}
	transportPort, wsPort, gatewayPort, err := validateRelayPorts(input.TransportPort, input.WSPort, input.GatewayPort)
	if err != nil {
		return nil, err
	}
	transports, err := normalizeRelayTransports(input.SupportedTransports)
	if err != nil {
		return nil, err
	}
	channel, err := normalizeUpdateChannel(input.UpdateChannel)
	if err != nil {
		return nil, err
	}
	metaJSON, err := encodeJSONObject(input.Metadata)
	if err != nil {
		return nil, newValidationError(errInvalidJSONPayload)
	}

	relayID, err := GenerateRandomToken("relay-", tunnelIDTokenBytes)
	if err != nil {
		return nil, err
	}
	accessToken, err := GenerateRandomToken("rly_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	gatewaySecret, err := GenerateRandomToken("gws_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	privKey, pubKey, err := GenerateNoiseKeypair()
	if err != nil {
		return nil, err
	}

	weight := input.Weight
	if weight <= 0 {
		weight = defaultRelayWeight
	}
	ipManual := true
	if input.IPManualOverride != nil {
		ipManual = *input.IPManualOverride
	}

	relay := &model.TunnelRelay{
		RelayID:                 relayID,
		PoolID:                  poolID,
		Name:                    name,
		AccessToken:             accessToken,
		PublicAddr:              publicAddr,
		IPManualOverride:        ipManual,
		TransportPort:           transportPort,
		WSPort:                  wsPort,
		GatewayAddr:             strings.TrimSpace(input.GatewayAddr),
		GatewayPort:             gatewayPort,
		GatewayTLS:              input.GatewayTLS,
		ComputeGatewayURL:       computeGatewayURL,
		GatewaySecret:           gatewaySecret,
		SupportedTransportsJSON: encodeJSONStringSlice(transports),
		NoisePrivateKey:         privKey,
		NoisePublicKey:          pubKey,
		GeoName:                 strings.TrimSpace(input.GeoName),
		GeoLatitude:             cloneCoordinate(input.GeoLatitude),
		GeoLongitude:            cloneCoordinate(input.GeoLongitude),
		GeoManualOverride:       input.GeoManualOverride,
		ZoneTag:                 strings.TrimSpace(input.ZoneTag),
		ColocatedEdgeNodeID:     strings.TrimSpace(input.ColocatedEdgeNodeID),
		Weight:                  weight,
		MaxTunnels:              max(0, input.MaxTunnels),
		Status:                  model.TunnelNodeStatusPending,
		RuntimeStatus:           "unknown",
		CapabilitiesJSON:        "[]",
		AutoUpdateEnabled:       input.AutoUpdateEnabled,
		UpdateChannel:           channel,
		UpdateTag:               strings.TrimSpace(input.UpdateTag),
		MetadataJSON:            metaJSON,
	}
	applyRelayGeo(ctx, relay, publicAddr)

	if err := repository.CreateTunnelRelay(ctx, relay); err != nil {
		return nil, err
	}
	websocket.NotifyTunnelPoolsChanged(ctx)

	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return buildRelayDeployView(ctx, relay, view, poolKeys[relay.PoolID]), nil
}

// UpdateRelay updates relay PoP configuration and wakes the relay + tunnels if needed.
func UpdateRelay(ctx context.Context, id uint, input RelayInput) (*RelayView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	computeGatewayURL, err := normalizeComputeGatewayURL(input.ComputeGatewayURL, relay.ComputeGatewayURL)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, newValidationError(errRelayNameRequired)
	}
	publicAddr := strings.TrimSpace(input.PublicAddr)
	if publicAddr == "" {
		return nil, newValidationError(errRelayPublicAddrRequired)
	}
	poolID, err := resolvePoolIDForMutation(ctx, input.PoolID, input.PoolKey)
	if err != nil {
		return nil, err
	}
	transportPort, wsPort, gatewayPort, err := validateRelayPorts(input.TransportPort, input.WSPort, input.GatewayPort)
	if err != nil {
		return nil, err
	}
	transports, err := normalizeRelayTransports(input.SupportedTransports)
	if err != nil {
		return nil, err
	}
	channel, err := normalizeUpdateChannel(input.UpdateChannel)
	if err != nil {
		return nil, err
	}

	relay.PoolID = poolID
	relay.Name = name
	relay.PublicAddr = publicAddr
	if input.IPManualOverride != nil {
		relay.IPManualOverride = *input.IPManualOverride
	}
	relay.TransportPort = transportPort
	relay.WSPort = wsPort
	relay.GatewayAddr = strings.TrimSpace(input.GatewayAddr)
	relay.GatewayPort = gatewayPort
	relay.GatewayTLS = input.GatewayTLS
	relay.ComputeGatewayURL = computeGatewayURL
	relay.SupportedTransportsJSON = encodeJSONStringSlice(transports)
	relay.GeoManualOverride = input.GeoManualOverride
	if input.GeoManualOverride {
		relay.GeoName = strings.TrimSpace(input.GeoName)
		relay.GeoLatitude = cloneCoordinate(input.GeoLatitude)
		relay.GeoLongitude = cloneCoordinate(input.GeoLongitude)
	} else {
		applyRelayGeo(ctx, relay, publicAddr)
	}
	relay.ZoneTag = strings.TrimSpace(input.ZoneTag)
	relay.ColocatedEdgeNodeID = strings.TrimSpace(input.ColocatedEdgeNodeID)
	if input.Weight > 0 {
		relay.Weight = input.Weight
	}
	relay.MaxTunnels = max(0, input.MaxTunnels)
	relay.AutoUpdateEnabled = input.AutoUpdateEnabled
	relay.UpdateChannel = channel
	relay.UpdateTag = strings.TrimSpace(input.UpdateTag)
	if input.Metadata != nil {
		metaJSON, err := encodeJSONObject(input.Metadata)
		if err != nil {
			return nil, newValidationError(errInvalidJSONPayload)
		}
		relay.MetadataJSON = metaJSON
	}

	if err := repository.UpdateTunnelRelayFields(ctx, relay,
		"pool_id", "name", "public_addr", "ip_manual_override",
		"transport_port", "ws_port", "gateway_addr", "gateway_port", "gateway_tls", "compute_gateway_url",
		"supported_transports_json", "geo_name", "geo_latitude", "geo_longitude",
		"geo_manual_override", "zone_tag", "colocated_edge_node_id", "weight",
		"max_tunnels", "auto_update_enabled", "update_channel", "update_tag", "metadata_json",
	); err != nil {
		return nil, err
	}

	websocket.NotifyTunnelRelayChanged(ctx, relay.RelayID)
	websocket.NotifyTunnelChanged(ctx, 0)
	websocket.NotifyAgentConfigChanged(ctx)

	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return &view, nil
}

// DeleteRelay removes a relay PoP, invalidating its attachments and waking Edge + connectors.
func DeleteRelay(ctx context.Context, id uint) error {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return err
	}
	websocket.DisconnectTunnelRelay(ctx, relay.RelayID, "relay deleted")
	if err := repository.DeleteTunnelRelay(ctx, id); err != nil {
		return err
	}
	websocket.NotifyTunnelChanged(ctx, 0)
	websocket.NotifyAgentConfigChanged(ctx)
	return nil
}

// RotateRelayToken rotates a relay PoP access token and drops active WS connections using the old token.
func RotateRelayToken(ctx context.Context, id uint) (*RelayDeployView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	newToken, err := GenerateRandomToken("rly_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	if err := repository.UpdateTunnelRelayColumns(ctx, relay, map[string]any{colTunnelAccessToken: newToken}); err != nil {
		return nil, err
	}
	relay.AccessToken = newToken
	websocket.DisconnectTunnelRelay(ctx, relay.RelayID, "access token rotated")
	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return buildRelayDeployView(ctx, relay, view, poolKeys[relay.PoolID]), nil
}

// SetRelayDraining marks a relay as draining so connectors perform Make-Before-Break migration away from it.
func SetRelayDraining(ctx context.Context, id uint, draining bool) (*RelayView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := repository.UpdateTunnelRelayColumns(ctx, relay, map[string]any{"draining": draining}); err != nil {
		return nil, err
	}
	relay.Draining = draining
	websocket.NotifyTunnelRelayChanged(ctx, relay.RelayID)
	websocket.NotifyTunnelChanged(ctx, 0)
	websocket.NotifyAgentConfigChanged(ctx)

	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return &view, nil
}

// QuarantineRelay isolates a relay PoP, revokes its token, disconnects WS, and removes it from Edge routing.
func QuarantineRelay(ctx context.Context, id uint, reason string) (*RelayView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	newToken, err := GenerateRandomToken("rly_revoked_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason == "" {
		trimmedReason = "isolated by administrator"
	}
	changes := map[string]any{
		colTunnelAccessToken:      newToken,
		colTunnelStatus:           model.TunnelNodeStatusQuarantined,
		colTunnelQuarantinedAt:    &now,
		colTunnelQuarantineReason: trimmedReason,
	}
	if err := repository.UpdateTunnelRelayColumns(ctx, relay, changes); err != nil {
		return nil, err
	}
	relay.AccessToken = newToken
	relay.Status = model.TunnelNodeStatusQuarantined
	relay.QuarantinedAt = &now
	relay.QuarantineReason = trimmedReason

	websocket.DisconnectTunnelRelay(ctx, relay.RelayID, trimmedReason)
	websocket.NotifyTunnelChanged(ctx, 0)
	websocket.NotifyAgentConfigChanged(ctx)

	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], now, resolveRelayOfflineWindow(ctx))
	return &view, nil
}

// UnquarantineRelay clears quarantine state on a relay and issues a fresh access token.
func UnquarantineRelay(ctx context.Context, id uint) (*RelayDeployView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	newToken, err := GenerateRandomToken("rly_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	changes := map[string]any{
		colTunnelAccessToken:      newToken,
		colTunnelStatus:           model.TunnelNodeStatusOffline,
		colTunnelQuarantinedAt:    nil,
		colTunnelQuarantineReason: "",
	}
	if err := repository.UpdateTunnelRelayColumns(ctx, relay, changes); err != nil {
		return nil, err
	}
	relay.AccessToken = newToken
	relay.Status = model.TunnelNodeStatusOffline
	relay.QuarantinedAt = nil
	relay.QuarantineReason = ""

	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return buildRelayDeployView(ctx, relay, view, poolKeys[relay.PoolID]), nil
}

// RequestRelayBinaryUpdate schedules a managed self-update on a relay PoP.
func RequestRelayBinaryUpdate(ctx context.Context, id uint, input BinaryUpdateInput) (*RelayView, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, id)
	if err != nil {
		return nil, err
	}
	channel, err := normalizeUpdateChannel(input.Channel)
	if err != nil {
		return nil, err
	}
	tag := strings.TrimSpace(input.Tag)
	if tag == "" {
		release, err := GetLatestTunnelRelease(ctx, channel)
		if err != nil {
			return nil, err
		}
		tag = release.TagName
	}
	if _, _, ok := parseTunnelReleaseVersion(tag); !ok {
		return nil, newValidationError(errRelayUpdateTagRequired)
	}
	changes := map[string]any{
		colTunnelUpdateRequested: true,
		"update_channel":         channel,
		"update_tag":             tag,
	}
	if err := repository.UpdateTunnelRelayColumns(ctx, relay, changes); err != nil {
		return nil, err
	}
	relay.UpdateRequested = true
	relay.UpdateChannel = channel
	relay.UpdateTag = tag
	websocket.NotifyTunnelRelayChanged(ctx, relay.RelayID)

	poolKeys := loadPoolKeyMap(ctx)
	view := buildRelayView(ctx, relay, poolKeys[relay.PoolID], time.Now().UTC(), resolveRelayOfflineWindow(ctx))
	return &view, nil
}

func parseComputeGatewayURL(raw string) (*url.URL, error) {
	endpoint, err := protocol.ParseComputeEndpoint(strings.TrimSpace(raw))
	if err != nil {
		return nil, newValidationError(errComputeGatewayURL)
	}
	return endpoint, nil
}

func normalizeComputeGatewayURL(input *string, previous string) (string, error) {
	if input == nil {
		return previous, nil
	}
	value := strings.TrimSpace(*input)
	if value == "" {
		return "", nil
	}
	endpoint, err := parseComputeGatewayURL(value)
	if err != nil {
		return "", err
	}
	return endpoint.String(), nil
}
