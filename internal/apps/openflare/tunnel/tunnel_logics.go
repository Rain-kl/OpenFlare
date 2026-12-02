// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"gorm.io/gorm"
)

// TunnelInput creates or updates a logical private-network tunnel.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelInput struct {
	ownerID            uint64
	RegionID           *uint          `json:"region_id"`
	Name               string         `json:"name"`
	Description        string         `json:"description"`
	PoolID             uint           `json:"pool_id"`
	PoolKey            string         `json:"pool_key"`
	HARelayCount       int            `json:"ha_relay_count"`
	PreferredTransport string         `json:"preferred_transport"`
	FallbackTransports []string       `json:"fallback_transports"`
	ClientProxyURL     string         `json:"client_proxy_url"`
	AllowedTargetCIDRs []string       `json:"allowed_target_cidrs"`
	BlockedTargetCIDRs []string       `json:"blocked_target_cidrs"`
	MaxConnectors      int            `json:"max_connectors"`
	Enabled            *bool          `json:"enabled"`
	AutoUpdateEnabled  bool           `json:"auto_update_enabled"`
	UpdateChannel      string         `json:"update_channel"`
	UpdateTag          string         `json:"update_tag"`
	Metadata           map[string]any `json:"metadata"`
}

// TunnelServiceInput creates or updates an L4 TCP/UDP exposed service on a tunnel.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelServiceInput struct {
	Name        string         `json:"name"`
	ServiceType string         `json:"service_type"`
	RelayID     uint           `json:"relay_id"`
	EdgeNodeID  uint           `json:"edge_node_id"`
	ListenPort  int            `json:"listen_port"`
	TargetAddr  string         `json:"target_addr"`
	Enabled     *bool          `json:"enabled"`
	Options     map[string]any `json:"options"`
}

// TunnelQuarantineInput carries an optional isolation reason.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelQuarantineInput struct {
	Reason string `json:"reason"`
}

// TunnelConnectorView describes a single openflared connector replica.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelConnectorView struct {
	ID              uint                                  `json:"id"`
	ConnectorID     string                                `json:"connector_id"`
	TunnelID        uint                                  `json:"tunnel_id"`
	Hostname        string                                `json:"hostname"`
	OSArch          string                                `json:"os_arch"`
	PublicIP        string                                `json:"public_ip"`
	Version         string                                `json:"version"`
	EngineVersion   string                                `json:"engine_version"`
	ContractVersion int                                   `json:"contract_version"`
	Capabilities    []string                              `json:"capabilities"`
	AppliedRevision int64                                 `json:"applied_revision"`
	Status          string                                `json:"status"`
	EffectiveStatus string                                `json:"effective_status"`
	WSConnected     bool                                  `json:"ws_connected"`
	LastError       string                                `json:"last_error"`
	ConnectedRelays []protocol.TunnelConnectedRelayReport `json:"connected_relays"`
	Draining        bool                                  `json:"draining"`
	RevokedAt       *time.Time                            `json:"revoked_at"`
	LastSeenAt      *time.Time                            `json:"last_seen_at"`
	CreatedAt       time.Time                             `json:"created_at"`
	UpdatedAt       time.Time                             `json:"updated_at"`
}

// TunnelAttachmentView describes one dynamic connector <-> relay session lease.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelAttachmentView struct {
	ID              uint       `json:"id"`
	TunnelID        uint       `json:"tunnel_id"`
	ConnectorID     string     `json:"connector_id"`
	RelayID         uint       `json:"relay_id"`
	RelayName       string     `json:"relay_name"`
	RelayPublicID   string     `json:"relay_public_id"`
	EdgeNodeID      uint       `json:"edge_node_id,omitempty"`
	PrimaryLink     bool       `json:"primary_link,omitempty"`
	ServiceName     string     `json:"service_name"`
	Transport       string     `json:"transport"`
	State           string     `json:"state"`
	RTTMs           int        `json:"rtt_ms"`
	ActiveStreams   int        `json:"active_streams"`
	RelayVerifiedAt *time.Time `json:"relay_verified_at"`
	LeaseExpiresAt  *time.Time `json:"lease_expires_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// TunnelServiceView describes an L4 TCP/UDP forwarding service attached to a tunnel.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelServiceView struct {
	ID          uint           `json:"id"`
	TunnelID    uint           `json:"tunnel_id"`
	Name        string         `json:"name"`
	ServiceType string         `json:"service_type"`
	RelayID     uint           `json:"relay_id"`
	EdgeNodeID  uint           `json:"edge_node_id"`
	ListenPort  int            `json:"listen_port"`
	TargetAddr  string         `json:"target_addr"`
	Enabled     bool           `json:"enabled"`
	Options     map[string]any `json:"options"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// TunnelBoundRouteView summarizes an HTTP ProxyRoute routed through a tunnel.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelBoundRouteView struct {
	RouteID              uint     `json:"route_id"`
	SiteName             string   `json:"site_name"`
	Domains              []string `json:"domains"`
	Enabled              bool     `json:"enabled"`
	TunnelTargetAddr     string   `json:"tunnel_target_addr"`
	TunnelTargetProtocol string   `json:"tunnel_target_protocol"`
}

// TunnelView is the console list representation of a logical tunnel.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelView struct {
	RegionID           *uint          `json:"region_id"`
	ID                 uint           `json:"id"`
	TunnelID           string         `json:"tunnel_id"`
	Name               string         `json:"name"`
	Description        string         `json:"description"`
	PoolID             uint           `json:"pool_id"`
	OwnerUserID        uint64         `json:"owner_user_id,string"`
	PoolKey            string         `json:"pool_key"`
	HARelayCount       int            `json:"ha_relay_count"`
	PreferredTransport string         `json:"preferred_transport"`
	FallbackTransports []string       `json:"fallback_transports"`
	ClientProxyURL     string         `json:"client_proxy_url"`
	AllowedTargetCIDRs []string       `json:"allowed_target_cidrs"`
	BlockedTargetCIDRs []string       `json:"blocked_target_cidrs"`
	MaxConnectors      int            `json:"max_connectors"`
	Enabled            bool           `json:"enabled"`
	ConfigRevision     int64          `json:"config_revision"`
	Status             string         `json:"status"`
	OnlineConnectors   int            `json:"online_connectors"`
	ActiveAttachments  int            `json:"active_attachments"`
	BoundRoutesCount   int64          `json:"bound_routes_count"`
	AutoUpdateEnabled  bool           `json:"auto_update_enabled"`
	UpdateRequested    bool           `json:"update_requested"`
	UpdateChannel      string         `json:"update_channel"`
	UpdateTag          string         `json:"update_tag"`
	QuarantinedAt      *time.Time     `json:"quarantined_at"`
	QuarantineReason   string         `json:"quarantine_reason"`
	Metadata           map[string]any `json:"metadata"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

// TunnelDeployView returns single-use/rotated connector deployment credentials.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelDeployView struct {
	Tunnel         TunnelView `json:"tunnel"`
	AccessToken    string     `json:"access_token"`
	BootstrapToken string     `json:"bootstrap_token"`
	ServerURL      string     `json:"server_url"`
	DeployCommand  string     `json:"deploy_command"`
}

// TunnelDetailView expands full topology, replicas, leases, L4 services, and bound HTTP routes for a tunnel.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelDetailView struct {
	Tunnel      TunnelView             `json:"tunnel"`
	Connectors  []TunnelConnectorView  `json:"connectors"`
	Attachments []TunnelAttachmentView `json:"attachments"`
	Services    []TunnelServiceView    `json:"services"`
	BoundRoutes []TunnelBoundRouteView `json:"bound_routes"`
}

// TunnelTopologyView aggregates the global tunnels, connectors, and active leases.
//
//nolint:revive // keeps explicit Tunnel prefix to distinguish from Relay and RelayPool types/handlers and preserve Swagger schema
type TunnelTopologyView struct {
	Relays      []RelayView            `json:"-"`
	Tunnels     []TunnelView           `json:"tunnels"`
	Connectors  []TunnelConnectorView  `json:"connectors"`
	Attachments []TunnelAttachmentView `json:"attachments"`
}

// ListTunnels returns all logical tunnels with aggregated connector/lease/route counters.
func ListTunnels(ctx context.Context) ([]TunnelView, error) {
	tunnels, err := repository.ListTunnels(ctx)
	if err != nil {
		return nil, err
	}
	poolKeys := loadPoolKeyMap(ctx)
	allConnectors, err := repository.ListTunnelConnectors(ctx, 0)
	if err != nil {
		return nil, err
	}
	allAttachments, err := repository.ListTunnelAttachments(ctx, 0, 0, "")
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	offlineWindow := resolveRelayOfflineWindow(ctx)

	onlineConnectorsByTunnel := make(map[uint]int)
	for _, c := range allConnectors {
		if computeConnectorEffectiveStatus(&c, websocket.IsConnectorConnected(c.ConnectorID), now, offlineWindow) == model.TunnelNodeStatusOnline {
			onlineConnectorsByTunnel[c.TunnelID]++
		}
	}
	activeAttByTunnel := make(map[uint]int)
	for _, att := range allAttachments {
		if att.State == model.TunnelAttachmentStateActive && (att.LeaseExpiresAt == nil || att.LeaseExpiresAt.After(now)) {
			activeAttByTunnel[att.TunnelID]++
		}
	}

	views := make([]TunnelView, 0, len(tunnels))
	for i := range tunnels {
		boundCount, err := repository.CountProxyRoutesByTunnelID(ctx, tunnels[i].ID)
		if err != nil {
			return nil, err
		}
		views = append(views, buildTunnelView(
			ctx, &tunnels[i], poolKeys[tunnels[i].PoolID],
			onlineConnectorsByTunnel[tunnels[i].ID], activeAttByTunnel[tunnels[i].ID], boundCount,
		))
	}
	return views, nil
}

// GetTunnelDetail returns complete metadata, connectors, attachments, L4 services, and bound HTTP routes.
func GetTunnelDetail(ctx context.Context, id uint) (*TunnelDetailView, error) {
	tunnel, err := repository.GetTunnelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	poolKeys := loadPoolKeyMap(ctx)
	connectors, err := repository.ListTunnelConnectors(ctx, id)
	if err != nil {
		return nil, err
	}
	attachments, err := repository.ListTunnelAttachments(ctx, id, 0, "")
	if err != nil {
		return nil, err
	}
	services, err := repository.ListTunnelServices(ctx, id, 0)
	if err != nil {
		return nil, err
	}
	routes, err := repository.ListProxyRoutesByTunnelID(ctx, id)
	if err != nil {
		return nil, err
	}

	relayMap := loadRelayMap(ctx)
	edgeMap, err := loadAttachmentEdges(ctx, attachments)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	offlineWindow := resolveRelayOfflineWindow(ctx)

	connectorViews := make([]TunnelConnectorView, 0, len(connectors))
	onlineCount := 0
	for i := range connectors {
		cv := buildConnectorView(ctx, &connectors[i], now, offlineWindow)
		if cv.EffectiveStatus == model.TunnelNodeStatusOnline {
			onlineCount++
		}
		connectorViews = append(connectorViews, cv)
	}

	attViews := make([]TunnelAttachmentView, 0, len(attachments))
	activeAttCount := 0
	for i := range attachments {
		if attachments[i].State == model.TunnelAttachmentStateActive && (attachments[i].LeaseExpiresAt == nil || attachments[i].LeaseExpiresAt.After(now)) {
			activeAttCount++
		}
		attViews = append(attViews, buildAttachmentView(&attachments[i], relayMap, edgeMap))
	}

	svcViews := make([]TunnelServiceView, 0, len(services))
	for i := range services {
		svcViews = append(svcViews, buildServiceView(ctx, &services[i]))
	}

	routeViews := make([]TunnelBoundRouteView, 0, len(routes))
	for _, r := range routes {
		domains := make([]string, 0, len(r.ZoneDomains))
		for _, zd := range r.ZoneDomains {
			domains = append(domains, zd.Domain)
		}
		routeViews = append(routeViews, TunnelBoundRouteView{
			RouteID:              r.ID,
			SiteName:             r.SiteName,
			Domains:              domains,
			Enabled:              r.Enabled,
			TunnelTargetAddr:     r.TunnelTargetAddr,
			TunnelTargetProtocol: r.TunnelTargetProtocol,
		})
	}

	view := buildTunnelView(ctx, tunnel, poolKeys[tunnel.PoolID], onlineCount, activeAttCount, int64(len(routes)))
	return &TunnelDetailView{
		Tunnel:      view,
		Connectors:  connectorViews,
		Attachments: attViews,
		Services:    svcViews,
		BoundRoutes: routeViews,
	}, nil
}

// GetTunnelDeploy returns the deployment token and CLI launch command for an existing tunnel.
func GetTunnelDeploy(ctx context.Context, id uint) (*TunnelDeployView, error) {
	tunnel, err := repository.GetTunnelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return buildTunnelDeployView(ctx, tunnel)
}

// CreateTunnel provisions a logical tunnel with an auto-generated access token.
func CreateTunnel(ctx context.Context, input TunnelInput) (*TunnelDeployView, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, newValidationError(errTunnelNameRequired)
	}
	poolID, err := resolveTunnelIngressScope(ctx, nil, input)
	if err != nil {
		return nil, err
	}
	haCount := input.HARelayCount
	if haCount == 0 {
		haCount = resolveDefaultHARelays(ctx)
	}
	if haCount < 1 || haCount > 10 {
		return nil, newValidationError(errTunnelHACountInvalid)
	}
	prefTransport, err := normalizePreferredTransport(input.PreferredTransport)
	if err != nil {
		return nil, err
	}
	fallbacks, err := normalizeFallbackTransports(input.FallbackTransports)
	if err != nil {
		return nil, err
	}
	allowedCIDRs, err := normalizeCIDRList(input.AllowedTargetCIDRs)
	if err != nil {
		return nil, err
	}
	blockedCIDRs, err := normalizeBlockedCIDRList(input.BlockedTargetCIDRs)
	if err != nil {
		return nil, err
	}
	if input.MaxConnectors < 0 {
		return nil, newValidationError(errTunnelMaxConnectorsInvalid)
	}
	channel, err := normalizeUpdateChannel(input.UpdateChannel)
	if err != nil {
		return nil, err
	}
	metaJSON, err := encodeJSONObject(input.Metadata)
	if err != nil {
		return nil, newValidationError(errInvalidJSONPayload)
	}

	tunnelID, err := GenerateRandomToken("tun-", tunnelIDTokenBytes)
	if err != nil {
		return nil, err
	}
	accessToken, err := GenerateRandomToken("tun_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}

	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}

	tunnel := &model.Tunnel{
		TunnelID:               tunnelID,
		Name:                   name,
		Description:            strings.TrimSpace(input.Description),
		PoolID:                 poolID,
		RegionID:               input.RegionID,
		AccessToken:            accessToken,
		HARelayCount:           haCount,
		PreferredTransport:     prefTransport,
		FallbackTransportsJSON: encodeJSONStringSlice(fallbacks),
		ClientProxyURL:         strings.TrimSpace(input.ClientProxyURL),
		AllowedTargetCIDRsJSON: encodeJSONStringSlice(allowedCIDRs),
		BlockedTargetCIDRsJSON: encodeJSONStringSlice(blockedCIDRs),
		MaxConnectors:          input.MaxConnectors,
		Enabled:                enabled,
		ConfigRevision:         1,
		AutoUpdateEnabled:      input.AutoUpdateEnabled,
		UpdateChannel:          channel,
		UpdateTag:              strings.TrimSpace(input.UpdateTag),
		MetadataJSON:           metaJSON,
	}
	if input.RegionID != nil {
		tunnel.OwnerUserID = input.ownerID
	}

	if err := repository.CreateTunnel(ctx, tunnel); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newValidationError(errTunnelRegionInvalid)
		}
		return nil, err
	}
	return buildTunnelDeployView(ctx, tunnel)
}

// UpdateTunnel updates tunnel configuration, increments config_revision, and wakes live connectors.
func UpdateTunnel(ctx context.Context, id uint, input TunnelInput) (*TunnelView, error) {
	var tunnel *model.Tunnel
	if err := repository.WithTunnelPortLock(func() error {
		var err error
		tunnel, err = updateTunnelLocked(ctx, id, input)
		return err
	}); err != nil {
		return nil, err
	}

	websocket.NotifyTunnelChanged(ctx, tunnel.ID)
	websocket.NotifyTunnelRelayChanged(ctx, "")
	websocket.NotifyAgentConfigChanged(ctx)

	detail, err := GetTunnelDetail(ctx, id)
	if err != nil {
		return nil, err
	}
	return &detail.Tunnel, nil
}

func updateTunnelLocked(ctx context.Context, id uint, input TunnelInput) (*model.Tunnel, error) {
	tunnel, err := repository.GetTunnelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, newValidationError(errTunnelNameRequired)
	}
	poolID, err := resolveTunnelIngressScope(ctx, tunnel, input)
	if err != nil {
		return nil, err
	}
	haCount := input.HARelayCount
	if haCount == 0 {
		haCount = tunnel.HARelayCount
	}
	if haCount < 1 || haCount > 10 {
		return nil, newValidationError(errTunnelHACountInvalid)
	}
	prefTransport, err := normalizePreferredTransport(input.PreferredTransport)
	if err != nil {
		return nil, err
	}
	fallbacks, err := normalizeFallbackTransports(input.FallbackTransports)
	if err != nil {
		return nil, err
	}
	allowedCIDRs, err := normalizeCIDRList(input.AllowedTargetCIDRs)
	if err != nil {
		return nil, err
	}
	blockedCIDRs, err := updatedTunnelBlockedCIDRs(ctx, tunnel, input.BlockedTargetCIDRs)
	if err != nil {
		return nil, err
	}
	if input.MaxConnectors < 0 {
		return nil, newValidationError(errTunnelMaxConnectorsInvalid)
	}
	channel, err := normalizeUpdateChannel(input.UpdateChannel)
	if err != nil {
		return nil, err
	}

	tunnel.Name = name
	tunnel.Description = strings.TrimSpace(input.Description)
	tunnel.PoolID = poolID
	if input.RegionID != nil {
		tunnel.RegionID = input.RegionID
		tunnel.OwnerUserID = input.ownerID
	}
	tunnel.HARelayCount = haCount
	tunnel.PreferredTransport = prefTransport
	tunnel.FallbackTransportsJSON = encodeJSONStringSlice(fallbacks)
	tunnel.ClientProxyURL = strings.TrimSpace(input.ClientProxyURL)
	tunnel.AllowedTargetCIDRsJSON = encodeJSONStringSlice(allowedCIDRs)
	tunnel.BlockedTargetCIDRsJSON = encodeJSONStringSlice(blockedCIDRs)
	tunnel.MaxConnectors = input.MaxConnectors
	if input.Enabled != nil {
		tunnel.Enabled = *input.Enabled
	}
	tunnel.ConfigRevision++
	tunnel.AutoUpdateEnabled = input.AutoUpdateEnabled
	tunnel.UpdateChannel = channel
	tunnel.UpdateTag = strings.TrimSpace(input.UpdateTag)
	if input.Metadata != nil {
		metaJSON, err := encodeJSONObject(input.Metadata)
		if err != nil {
			return nil, newValidationError(errInvalidJSONPayload)
		}
		tunnel.MetadataJSON = metaJSON
	}

	if err := repository.UpdateTunnelFields(ctx, tunnel,
		"name", "description", "pool_id", "region_id", "owner_user_id", "ha_relay_count", "preferred_transport",
		"fallback_transports_json", "client_proxy_url", "allowed_target_cidrs_json",
		"blocked_target_cidrs_json", "max_connectors", "enabled", "config_revision",
		"auto_update_enabled", "update_channel", "update_tag", "metadata_json",
	); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newValidationError(errTunnelRegionInvalid)
		}
		return nil, err
	}
	return tunnel, nil
}

func resolveTunnelIngressScope(ctx context.Context, current *model.Tunnel, input TunnelInput) (uint, error) {
	if current != nil && current.OwnerUserID != 0 && current.OwnerUserID != input.ownerID {
		return 0, newNotFoundError(errTunnelNotFound)
	}
	if input.RegionID == nil {
		if current != nil && current.RegionID != nil {
			return current.PoolID, nil
		}
		return resolvePoolIDForMutation(ctx, input.PoolID, input.PoolKey)
	}
	if input.ownerID == 0 {
		return 0, newValidationError(errTunnelRegionInvalid)
	}
	if current == nil {
		return 0, nil
	}
	if current.RegionID != nil && *current.RegionID == *input.RegionID {
		return current.PoolID, nil
	}
	next := *current
	next.RegionID, next.OwnerUserID = input.RegionID, input.ownerID
	return current.PoolID, validateRegionServiceBindings(ctx, &next)
}

func validateRegionServiceBindings(ctx context.Context, tun *model.Tunnel) error {
	services, err := repository.ListTunnelServices(ctx, tun.ID, 0)
	if err != nil {
		return err
	}
	for _, service := range services {
		if !service.Enabled {
			continue
		}
		if service.RelayID != 0 && service.EdgeNodeID == 0 {
			return newValidationError(errTunnelRegionL4MigrationRequired)
		}
		if service.EdgeNodeID != 0 {
			if err := validateL4Edge(ctx, tun, service.EdgeNodeID, service.ServiceType, service.ListenPort, service.ID, true); err != nil {
				return err
			}
			continue
		}
		if service.RelayID == 0 {
			if err := validateFloatingL4Port(ctx, tun, service.ServiceType, service.ListenPort, service.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func updatedTunnelBlockedCIDRs(ctx context.Context, tun *model.Tunnel, input []string) ([]string, error) {
	if input == nil {
		return decodeJSONStringSlice(ctx, tun.BlockedTargetCIDRsJSON), nil
	}
	return normalizeCIDRList(input)
}

// DeleteTunnel removes an unbound logical tunnel and disconnects all active connectors.
func DeleteTunnel(ctx context.Context, id uint) error {
	if _, err := repository.GetTunnelByID(ctx, id); err != nil {
		return err
	}
	boundCount, err := repository.CountProxyRoutesByTunnelID(ctx, id)
	if err != nil {
		return err
	}
	if boundCount > 0 {
		return newConflictError(errTunnelInUseByProxyRoutes)
	}
	websocket.DisconnectTunnel(ctx, id, "tunnel deleted")
	if err := repository.DeleteTunnel(ctx, id); err != nil {
		return err
	}
	websocket.NotifyTunnelRelayChanged(ctx, "")
	websocket.NotifyAgentConfigChanged(ctx)
	return nil
}

// RotateTunnelToken issues a new access token for connectors and drops active connections.
func RotateTunnelToken(ctx context.Context, id uint) (*TunnelDeployView, error) {
	tunnel, err := repository.GetTunnelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	newToken, err := GenerateRandomToken("tun_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	if err := repository.UpdateTunnelColumns(ctx, tunnel, map[string]any{colTunnelAccessToken: newToken}); err != nil {
		return nil, err
	}
	tunnel.AccessToken = newToken
	websocket.DisconnectTunnel(ctx, tunnel.ID, "tunnel access token rotated")
	return buildTunnelDeployView(ctx, tunnel)
}

// QuarantineTunnel isolates a tunnel, rotates its token, drops connectors, and updates Edge routing.
func QuarantineTunnel(ctx context.Context, id uint, reason string) (*TunnelView, error) {
	tunnel, err := repository.GetTunnelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	newToken, err := GenerateRandomToken("tun_revoked_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason == "" {
		trimmedReason = "isolated by administrator"
	}
	if err := repository.UpdateTunnelColumns(ctx, tunnel, map[string]any{
		colTunnelAccessToken:      newToken,
		colTunnelQuarantinedAt:    &now,
		colTunnelQuarantineReason: trimmedReason,
	}); err != nil {
		return nil, err
	}
	websocket.DisconnectTunnel(ctx, tunnel.ID, trimmedReason)
	websocket.NotifyTunnelRelayChanged(ctx, "")
	websocket.NotifyAgentConfigChanged(ctx)

	detail, err := GetTunnelDetail(ctx, id)
	if err != nil {
		return nil, err
	}
	return &detail.Tunnel, nil
}

// UnquarantineTunnel clears tunnel quarantine and issues a fresh access token.
func UnquarantineTunnel(ctx context.Context, id uint) (*TunnelDeployView, error) {
	tunnel, err := repository.GetTunnelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	newToken, err := GenerateRandomToken("tun_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	if err := repository.UpdateTunnelColumns(ctx, tunnel, map[string]any{
		colTunnelAccessToken:      newToken,
		colTunnelQuarantinedAt:    nil,
		colTunnelQuarantineReason: "",
	}); err != nil {
		return nil, err
	}
	tunnel.AccessToken = newToken
	tunnel.QuarantinedAt = nil
	tunnel.QuarantineReason = ""
	websocket.NotifyAgentConfigChanged(ctx)
	return buildTunnelDeployView(ctx, tunnel)
}

// RevokeConnector permanently revokes a specific connector replica and tears down its attachments.
func RevokeConnector(ctx context.Context, tunnelID uint, connectorID string) error {
	if _, err := repository.GetTunnelByID(ctx, tunnelID); err != nil {
		return err
	}
	connector, err := repository.GetTunnelConnectorByConnectorID(ctx, strings.TrimSpace(connectorID))
	if err != nil {
		return err
	}
	if connector.TunnelID != tunnelID {
		return newNotFoundError(errTunnelConnectorNotFound)
	}
	now := time.Now().UTC()
	if err := repository.UpdateTunnelConnectorColumns(ctx, connector.ID, map[string]any{
		"revoked_at":    &now,
		colTunnelStatus: model.TunnelNodeStatusQuarantined,
	}); err != nil {
		return err
	}
	if err := repository.DeleteTunnelAttachmentsByConnector(ctx, connector.ConnectorID); err != nil {
		return err
	}
	websocket.DisconnectTunnelConnector(ctx, connector.ConnectorID, "connector revoked", true)
	websocket.NotifyTunnelRelayChanged(ctx, "")
	websocket.NotifyAgentConfigChanged(ctx)
	return nil
}

// RequestTunnelBinaryUpdate schedules a managed self-update across a tunnel's connectors.
func RequestTunnelBinaryUpdate(ctx context.Context, id uint, input BinaryUpdateInput) (*TunnelView, error) {
	tunnel, err := repository.GetTunnelByID(ctx, id)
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
	if err := repository.UpdateTunnelColumns(ctx, tunnel, map[string]any{
		colTunnelUpdateRequested: true,
		"update_channel":         channel,
		"update_tag":             tag,
	}); err != nil {
		return nil, err
	}
	websocket.NotifyTunnelChanged(ctx, tunnel.ID)
	detail, err := GetTunnelDetail(ctx, id)
	if err != nil {
		return nil, err
	}
	return &detail.Tunnel, nil
}

func bumpTunnelAndNotify(ctx context.Context, tunnelID uint) {
	if err := repository.IncrementTunnelConfigRevision(ctx, tunnelID); err != nil {
		return
	}
	websocket.NotifyTunnelChanged(ctx, tunnelID)
	websocket.NotifyTunnelRelayChanged(ctx, "")
	websocket.NotifyAgentConfigChanged(ctx)
}
