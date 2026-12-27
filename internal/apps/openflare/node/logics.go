// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"

	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	ofws "github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"gorm.io/gorm"
)

// AgentUpdateRepo returns the configured node release repository.
func AgentUpdateRepo(ctx context.Context) string {
	config, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyAgentUpdateRepo)
	if err != nil || strings.TrimSpace(config.Value) == "" {
		return "Rain-kl/OpenFlare" // 默认值
	}
	return strings.TrimSpace(config.Value)
}

// Input is the create/update node payload.
type Input struct {
	OwnerUserID           uint64            `json:"-"`
	Name                  string            `json:"name"`
	IP                    string            `json:"ip"`
	OFCPeerListenPort     *uint16           `json:"ofc_peer_listen_port"`
	IPManualOverride      *bool             `json:"ip_manual_override"`
	IPv4Override          *string           `json:"ipv4_override,omitempty"`
	IPv6Override          *string           `json:"ipv6_override,omitempty"`
	AutoUpdateEnabled     bool              `json:"auto_update_enabled"`
	GeoName               string            `json:"geo_name"`
	GeoLatitude           *float64          `json:"geo_latitude"`
	GeoLongitude          *float64          `json:"geo_longitude"`
	GeoManualOverride     bool              `json:"geo_manual_override"`
	NodeType              string            `json:"node_type"`
	CapacityBandwidthMbps int               `json:"capacity_bandwidth_mbps"`
	CapacityConnections   int               `json:"capacity_connections"`
	CapacityWeight        int               `json:"capacity_weight"`
	Tags                  []TagBindingInput `json:"tags"`
}

// AgentUpdateInput requests an agent self-update on a node.
type AgentUpdateInput struct {
	Channel string `json:"channel"`
	TagName string `json:"tag_name"`
}

// AgentReleaseInfo describes the latest agent release for a node.
type AgentReleaseInfo struct {
	TagName          string `json:"tag_name"`
	Body             string `json:"body"`
	HTMLURL          string `json:"html_url"`
	PublishedAt      string `json:"published_at"`
	CurrentVersion   string `json:"current_version"`
	HasUpdate        bool   `json:"has_update"`
	Channel          string `json:"channel"`
	Prerelease       bool   `json:"prerelease"`
	UpdateRequested  bool   `json:"update_requested"`
	RequestedChannel string `json:"requested_channel"`
	RequestedTag     string `json:"requested_tag"`
}

// BootstrapView exposes the global discovery token.
type BootstrapView struct {
	DiscoveryToken string `json:"discovery_token"`
}

// View is the admin-facing node representation.
type View struct {
	ID                        uint                      `json:"id"`
	OwnerUserID               uint64                    `json:"owner_user_id,string"`
	NodeID                    string                    `json:"node_id"`
	Name                      string                    `json:"name"`
	IP                        string                    `json:"ip"`
	OFCPeerListenPort         uint16                    `json:"ofc_peer_listen_port,omitempty"`
	TunnelIngressPort         uint16                    `json:"tunnel_ingress_port"`
	TunnelIngressLivePort     uint16                    `json:"tunnel_ingress_live_port"`
	IPManualOverride          bool                      `json:"ip_manual_override"`
	IPv4Probed                bool                      `json:"ipv4_probed,omitempty"`
	IPv4Override              string                    `json:"ipv4_override"`
	IPv4                      string                    `json:"ipv4"`
	IPv6Override              string                    `json:"ipv6_override"`
	IPv6                      string                    `json:"ipv6"`
	ASN                       uint32                    `json:"asn"`
	ASNOrg                    string                    `json:"asn_org"`
	GeoName                   string                    `json:"geo_name"`
	GeoLatitude               *float64                  `json:"geo_latitude"`
	GeoLongitude              *float64                  `json:"geo_longitude"`
	GeoManualOverride         bool                      `json:"geo_manual_override"`
	GeoSource                 string                    `json:"geo_source"`
	CapacityBandwidthMbps     int                       `json:"capacity_bandwidth_mbps"`
	CapacityConnections       int                       `json:"capacity_connections"`
	CapacityWeight            int                       `json:"capacity_weight"`
	Tags                      []cpnode.TagSummary       `json:"tags"`
	AccessToken               string                    `json:"access_token"`
	AutoUpdateEnabled         bool                      `json:"auto_update_enabled"`
	EdgeUpdateSupported       bool                      `json:"edge_update_supported"`
	UpdateRequested           bool                      `json:"update_requested"`
	UpdateChannel             string                    `json:"update_channel"`
	UpdateTag                 string                    `json:"update_tag"`
	RestartEdgeRequested      bool                      `json:"restart_edge_requested"`
	Version                   string                    `json:"version"`
	ExtVersion                string                    `json:"ext_version"`
	EdgeStatus                string                    `json:"edge_status"`
	EdgeMessage               string                    `json:"edge_message"`
	Status                    string                    `json:"status"`
	CurrentVersion            string                    `json:"current_version"`
	LastSeenAt                any                       `json:"last_seen_at"`
	LastHeartbeatAt           *time.Time                `json:"-"`
	LastError                 string                    `json:"last_error"`
	LatestApplyResult         string                    `json:"latest_apply_result"`
	LatestApplyMessage        string                    `json:"latest_apply_message"`
	LatestApplyChecksum       string                    `json:"latest_apply_checksum"`
	LatestMainConfigChecksum  string                    `json:"latest_main_config_checksum"`
	LatestRouteConfigChecksum string                    `json:"latest_route_config_checksum"`
	LatestSupportFileCount    int                       `json:"latest_support_file_count"`
	LatestApplyAt             *time.Time                `json:"latest_apply_at"`
	CreatedAt                 time.Time                 `json:"created_at"`
	UpdatedAt                 time.Time                 `json:"updated_at"`
	NodeType                  string                    `json:"node_type"`
	QuarantinedAt             *time.Time                `json:"quarantined_at"`
	QuarantineReason          string                    `json:"quarantine_reason"`
	IsQuarantined             bool                      `json:"is_quarantined"`
	Monitoring                *MonitoringView           `json:"monitoring,omitempty"`
	ComputeCapacity           *protocol.ComputeCapacity `json:"compute_capacity,omitempty"`
	ComputeTargetExecutor     bool                      `json:"compute_target_executor,omitempty"`
	ComputeCapacityAt         *time.Time                `json:"compute_capacity_at,omitempty"`
	ComputeInvokeSocket       string                    `json:"compute_invoke_socket,omitempty"`
	HostFingerprint           string                    `json:"host_fingerprint,omitempty"`
}

// ObservabilityQuery filters node observability data.
type ObservabilityQuery struct {
	Hours    int  `form:"hours" json:"hours"`
	Limit    int  `form:"limit" json:"limit"`
	Realtime bool `form:"realtime" json:"realtime"`
}

// ObservabilityView is the node observability API response.
type ObservabilityView = observability.NodeView

// HealthEventCleanupResult reports health event cleanup outcome.
type HealthEventCleanupResult = observability.HealthEventCleanupResult

// ListNodes returns all node views with latest apply log metadata.
func ListNodes(ctx context.Context) ([]*View, error) {
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	return buildNodeViews(ctx, nodes, time.Now())
}

func buildNodeViews(ctx context.Context, nodes []cpnode.OpenFlareNode, now time.Time) ([]*View, error) {
	nodeIDs := make([]string, 0, len(nodes))
	for _, node := range nodes {
		nodeIDs = append(nodeIDs, node.NodeID)
	}
	latestLogs, err := publication.LatestApplyLogs(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	addresses, err := cpnode.ReportedAddresses(ctx, nodes)
	if err != nil {
		return nil, err
	}
	views := make([]*View, 0, len(nodes))
	for _, node := range nodes {
		view := buildNodeView(&node)
		addr := addresses[node.NodeID].EffectiveAddresses(&node, false)
		view.IPv4, view.IPv6 = addr.IPv4, addr.IPv6
		view.Status = computeNodeStatusAt(&node, now)
		if log, ok := latestLogs[node.NodeID]; ok {
			view.LatestApplyResult = log.Result
			view.LatestApplyMessage = log.Message
			view.LatestApplyChecksum = log.Checksum
			view.LatestMainConfigChecksum = log.MainConfigChecksum
			view.LatestRouteConfigChecksum = log.RouteConfigChecksum
			view.LatestSupportFileCount = log.SupportFileCount
			view.LatestApplyAt = &log.CreatedAt
		}
		views = append(views, view)
	}
	attachNodeTagsToViews(ctx, views)
	return views, nil
}

// CreateNode creates a reserved node with generated node_id and access_token.
func CreateNode(ctx context.Context, input Input) (*View, error) {
	name, ip, geoName, geoLatitude, geoLongitude, geoManualOverride, err := normalizeNodeInput(input)
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, newValidationError(errNodeNameRequired)
	}
	tagSpecs, err := validateNodeCapacityAndTags(input)
	if err != nil {
		return nil, err
	}

	geoSource := ""
	if geoManualOverride {
		geoSource = pkgnetintel.GeoSourceManual
	}
	capacityWeight := input.CapacityWeight
	if capacityWeight == 0 {
		capacityWeight = defaultNodeCapacityWt
	}
	node := &cpnode.OpenFlareNode{
		OwnerUserID: input.OwnerUserID,
		Name:        name,

		GeoName:               geoName,
		GeoLatitude:           geoLatitude,
		GeoLongitude:          geoLongitude,
		GeoManualOverride:     geoManualOverride,
		GeoSource:             geoSource,
		OFCPeerListenPort:     cpnode.DefaultOFCPeerPort,
		CapacityBandwidthMbps: input.CapacityBandwidthMbps,
		CapacityConnections:   input.CapacityConnections,
		CapacityWeight:        capacityWeight,
		Version:               "",
		ExtVersion:            "",
		Status:                nodeStatusPending,
		AutoUpdateEnabled:     input.AutoUpdateEnabled,
		NodeType:              normalizeNodeType(input.NodeType),
		CapabilitiesJSON:      "[]",
	}
	if err := setNodeAddresses(node, input, ip, cpnode.Addresses{}); err != nil {
		return nil, err
	}
	ip = node.IP
	if err := setOFCPeerListenPort(node, input.OFCPeerListenPort); err != nil {
		return nil, err
	}
	node.NodeID, err = cpnode.NewServerNodeID()
	if err != nil {
		return nil, err
	}
	node.AccessToken, err = cpnode.NewAccessToken()
	if err != nil {
		return nil, err
	}
	node.Engine = enginePingora
	if !geoManualOverride && ip != "" {
		ofgeoip.ApplyNodeGeoFromIP(ctx, node, ip)
	}
	netintel.EnrichNodeASN(node)
	err = cptunnel.WithTunnelPortLock(func() error {
		return cpnode.CreateNodeWithTags(ctx, node, tagSpecs, cptunnel.IngressAvailable)
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return nil, newConflictError(errNodeIDConflict)
		}
		return nil, nodeTagBindingError(err)
	}
	if node.NodeType == nodeTypeEdgeNode {
		listener.EmitNodeRegistered(ctx, node.NodeID)
	}
	view := buildNodeView(node)
	addr := cpnode.Addresses{}.EffectiveAddresses(node, false)
	view.IPv4, view.IPv6 = addr.IPv4, addr.IPv6
	attachNodeTagsToViews(ctx, []*View{view})
	return view, nil
}

// UpdateNode updates an existing node.
func UpdateNode(ctx context.Context, id uint, input Input) (*View, error) {
	name, ip, geoName, geoLatitude, geoLongitude, geoManualOverride, err := normalizeNodeInput(input)
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, newValidationError(errNodeNameRequired)
	}
	tagSpecs, err := validateNodeCapacityAndTags(input)
	if err != nil {
		return nil, err
	}
	node, err := cpnode.GetNodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	previousRouting := nodeRoutingSettings(node)
	previousPort := node.OFCPeerListenPort
	if err := setOFCPeerListenPort(node, input.OFCPeerListenPort); err != nil {
		return nil, err
	}
	oldIP := node.IP
	before4, before6 := node.IPv4Override, node.IPv6Override
	addresses, err := cpnode.ReportedAddresses(ctx, []cpnode.OpenFlareNode{*node})
	if err != nil {
		return nil, err
	}
	if err := setNodeAddresses(node, input, ip, addresses[node.NodeID]); err != nil {
		return nil, err
	}
	ipChanged := oldIP != node.IP
	node.Name = name
	if ipChanged {
		node.ASN = 0
		node.ASNOrg = ""
	}
	netintel.EnrichNodeASN(node)
	node.GeoName = geoName
	node.GeoLatitude = geoLatitude
	node.GeoLongitude = geoLongitude
	node.GeoManualOverride = geoManualOverride
	if geoManualOverride {
		node.GeoSource = pkgnetintel.GeoSourceManual
	} else {
		ofgeoip.ApplyNodeGeoFromIP(ctx, node, node.IP)
	}
	node.CapacityBandwidthMbps = input.CapacityBandwidthMbps
	node.CapacityConnections = input.CapacityConnections
	if input.CapacityWeight > 0 {
		node.CapacityWeight = input.CapacityWeight
	} else {
		node.CapacityWeight = normalizeNodeCapacityWeight(node.CapacityWeight)
	}
	node.AutoUpdateEnabled = input.AutoUpdateEnabled
	fields := []string{
		"name", "ip", "ip_manual_override", "ipv4_override", "ipv6_override", "asn", "asn_org",
		"geo_name", "geo_latitude", "geo_longitude", "geo_manual_override",
		"geo_source", "capacity_bandwidth_mbps", "capacity_connections", "capacity_weight",
		"auto_update_enabled",
	}
	if previousPort != node.OFCPeerListenPort {
		node.OFCPeerPort, node.OFCPeerCertificate, node.OFCPeerLinksJSON, node.OFCPeerLinksAt = 0, "", "", nil
		fields = append(fields, "ofc_peer_listen_port", "ofc_peer_port", "ofc_peer_certificate", "ofc_peer_links_json", "ofc_peer_links_at")
	}
	if err = cpnode.UpdateNodeWithTags(ctx, node, tagSpecs, fields...); err != nil {
		return nil, nodeTagBindingError(err)
	}
	if ipChanged || before4 != node.IPv4Override || before6 != node.IPv6Override {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "node_addresses"})
	}
	if previousRouting != nodeRoutingSettings(node) || input.Tags != nil {
		ofws.NotifyAgentConfigChanged(ctx)
	}
	if ipChanged {
		if _, dispatchErr := cf.DispatchNodeSync(ctx, node.ID, "cloudflare_node_ip_update"); dispatchErr != nil {
			logger.ErrorF(ctx, "[Cloudflare] enqueue node sync failed: node_id=%d error=%v", node.ID, dispatchErr)
		}
	}
	view := buildNodeView(node)
	addr := addresses[node.NodeID].EffectiveAddresses(node, false)
	view.IPv4, view.IPv6 = addr.IPv4, addr.IPv6
	attachNodeTagsToViews(ctx, []*View{view})
	return view, nil
}

// SetTunnelIngressPort updates only the Edge's TCP ingress setting.
func SetTunnelIngressPort(ctx context.Context, ownerID uint64, id uint, port uint16) error {
	if err := cptunnel.WithTunnelPortLock(func() error {
		node, err := cpnode.GetNodeByID(ctx, id)
		if err != nil {
			return err
		}
		if ownerID == 0 || node.OwnerUserID != ownerID || node.NodeType != "edge_node" {
			return gorm.ErrRecordNotFound
		}
		if node.TunnelIngressPort == port {
			return nil
		}
		if port != 0 {
			matches, err := cptunnel.ListEnabledOwnerTunnelServicesByPort(ctx, node.OwnerUserID, cptunnel.TunnelTransportTCP, int(port), 0)
			if err != nil {
				return err
			}
			conflict, err := cptunnel.EdgeHasRegionConflictWithServices(ctx, node.OwnerUserID, node, matches)
			if err != nil {
				return err
			}
			if conflict {
				return newConflictError(errTunnelIngressPortConflict)
			}
		}
		return cpnode.UpdateNodeColumns(ctx, node, map[string]any{
			"tunnel_ingress_port": port, "tunnel_ingress_live_port": 0,
		})
	}); err != nil {
		return err
	}
	ofws.NotifyAgentConfigChanged(ctx)
	return nil
}

// DeleteNode removes a node by id.
func DeleteNode(ctx context.Context, id uint) error {
	target, err := cpnode.GetNodeByID(ctx, id)
	if err != nil {
		return err
	}
	if err := cpnode.DeleteNode(ctx, id); err != nil {
		return err
	}
	if err := cpnode.DeleteTagBindings(ctx, target.NodeID); err != nil {
		logger.WarnF(ctx, "failed to cleanup tag bindings for deleted node %s: %v", target.NodeID, err)
	}
	listener.EmitNodeDeleted(ctx, target.NodeID)
	return nil
}

// GetBootstrapToken returns the global discovery token, creating one if missing.
func GetBootstrapToken(ctx context.Context) (*BootstrapView, error) {
	token, err := ensureGlobalDiscoveryToken(ctx)
	if err != nil {
		return nil, err
	}
	return &BootstrapView{DiscoveryToken: token}, nil
}

// RotateBootstrapToken rotates the global discovery token.
func RotateBootstrapToken(ctx context.Context) (*BootstrapView, error) {
	token, err := cpnode.NewAccessToken()
	if err != nil {
		return nil, err
	}
	if err = settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyAgentDiscoveryToken, token); err != nil {
		return nil, err
	}
	return &BootstrapView{DiscoveryToken: token}, nil
}

// GetAgentRelease checks the latest agent release for a node.
func GetAgentRelease(ctx context.Context, id uint, channel string) (*AgentReleaseInfo, error) {
	node, err := cpnode.GetNodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !isEdgeEngineNode(node) {
		return nil, newConflictError(errEdgeEngineRequired)
	}
	normalized := normalizeReleaseChannel(channel)
	release, err := fetchEdgeRelease(ctx, AgentUpdateRepo(ctx), normalized, "")
	if err != nil {
		return nil, err
	}
	return buildNodeAgentReleaseView(node, release, normalized), nil
}

// RequestAgentUpdate marks a node for manual agent update.
func RequestAgentUpdate(ctx context.Context, id uint, input AgentUpdateInput) (*View, error) {
	node, err := cpnode.GetNodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if node.IsQuarantined() {
		return nil, newConflictError(errNodeQuarantined)
	}
	if !isEdgeEngineNode(node) {
		return nil, newConflictError(errEdgeEngineRequired)
	}
	channel := normalizeReleaseChannel(input.Channel)
	tagName, err := resolveEdgeUpdateTag(ctx, node, channel, strings.TrimSpace(input.TagName))
	if err != nil {
		return nil, err
	}
	node.UpdateRequested = true
	node.UpdateChannel = channel.String()
	node.UpdateTag = tagName
	if err = cpnode.UpdateNodeFields(ctx, node, "update_requested", "update_channel", "update_tag"); err != nil {
		return nil, err
	}
	return buildNodeView(node), nil
}

func resolveEdgeUpdateTag(ctx context.Context, node *cpnode.OpenFlareNode, channel releaseChannel, tag string) (string, error) {
	if !node.HasCapability(cpnode.EdgeUpdateCapability) {
		return "", newValidationError(errEdgeUpdateUnsupported)
	}
	release, err := fetchEdgeRelease(ctx, AgentUpdateRepo(ctx), channel, tag)
	if err != nil {
		return "", err
	}
	if release == nil || !isNewerEdgeRelease(node.Version, release.TagName) {
		return "", newValidationError(errEdgeUpdateUnavailable)
	}
	return release.TagName, nil
}

// RequestEdgeRestart marks a node for Edge runtime restart.
func RequestEdgeRestart(ctx context.Context, id uint) (*View, error) {
	node, err := cpnode.GetNodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if node.IsQuarantined() {
		return nil, newConflictError(errNodeQuarantined)
	}
	node.RestartEdgeRequested = true
	if err = cpnode.UpdateNodeFields(ctx, node, "restart_edge_requested"); err != nil {
		return nil, err
	}
	return buildNodeView(node), nil
}

// RequestForceSync sends a forced configuration refresh to a connected Edge.
func RequestForceSync(ctx context.Context, id uint) (*View, error) {
	node, err := cpnode.GetNodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if node.IsQuarantined() {
		return nil, newConflictError(errNodeQuarantined)
	}
	engine := node.Engine
	if engine != enginePingora {
		return nil, newConflictError(errNodeForceSyncFailed)
	}
	_, err = publication.ActiveSiteMetadata(ctx)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[Node] load active configuration for force sync failed: %v", err)
		}
		return nil, newConflictError(errNoActiveConfigVersion)
	}
	if !ofws.SendForceSyncConfig(node.NodeID) {
		return nil, newConflictError(errNodeForceSyncFailed)
	}
	return buildNodeView(node), nil
}

// GetObservability returns observability details for a node.
func GetObservability(ctx context.Context, id uint, query ObservabilityQuery) (*ObservabilityView, error) {
	return observability.GetNodeObservability(ctx, id, observability.NodeQuery{
		Hours:    query.Hours,
		Limit:    query.Limit,
		Realtime: query.Realtime,
	})
}

// CleanupHealthEvents removes all health events for a node.
func CleanupHealthEvents(ctx context.Context, id uint) (*HealthEventCleanupResult, error) {
	return observability.CleanupHealthEvents(ctx, id)
}

func ensureGlobalDiscoveryToken(ctx context.Context) (string, error) {
	// 从 SystemConfig 读取 Agent 发现令牌
	config, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyAgentDiscoveryToken)
	if err == nil && strings.TrimSpace(config.Value) != "" {
		return strings.TrimSpace(config.Value), nil
	}

	// 如果不存在，生成新令牌并保存
	token, err := cpnode.NewAccessToken()
	if err != nil {
		return "", err
	}

	// 更新到 SystemConfig
	if err = settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyAgentDiscoveryToken, token); err != nil {
		return "", err
	}
	return token, nil
}

// ValidateDiscoveryToken validates the global discovery token.
func ValidateDiscoveryToken(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return newValidationError("missing discovery token")
	}
	discoveryToken, err := ensureGlobalDiscoveryToken(ctx)
	if err != nil {
		return err
	}
	if !tokenEqual(token, discoveryToken) {
		return newValidationError("invalid discovery token") // error 消息首字母小写
	}
	return nil
}
