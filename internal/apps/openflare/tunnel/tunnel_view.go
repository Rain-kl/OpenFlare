// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

// GetTopology returns the global control-plane view of pools, relays, tunnels, connectors, and attachments.
func GetTopology(ctx context.Context) (*TunnelTopologyView, error) {
	pools, err := ListPools(ctx)
	if err != nil {
		return nil, err
	}
	relays, err := ListRelays(ctx)
	if err != nil {
		return nil, err
	}
	tunnels, err := ListTunnels(ctx)
	if err != nil {
		return nil, err
	}
	connectors, err := repository.ListTunnelConnectors(ctx, 0)
	if err != nil {
		return nil, err
	}
	attachments, err := repository.ListTunnelAttachments(ctx, 0, 0, "")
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
	for i := range connectors {
		connectorViews = append(connectorViews, buildConnectorView(ctx, &connectors[i], now, offlineWindow))
	}
	attViews := make([]TunnelAttachmentView, 0, len(attachments))
	for i := range attachments {
		attViews = append(attViews, buildAttachmentView(&attachments[i], relayMap, edgeMap))
	}
	return &TunnelTopologyView{
		Pools:       pools,
		Relays:      relays,
		Tunnels:     tunnels,
		Connectors:  connectorViews,
		Attachments: attViews,
	}, nil
}

func buildTunnelDeployView(ctx context.Context, tunnel *model.Tunnel) (*TunnelDeployView, error) {
	poolKeys := loadPoolKeyMap(ctx)
	serverURL := resolveControlPlaneServerURL(ctx)
	poolKey := poolKeys[tunnel.PoolID]
	wrapped, err := EncodeBootstrapToken(serverURL, bootstrapKindTunnel, tunnel.AccessToken, poolKey)
	if err != nil {
		wrapped = tunnel.AccessToken
	}
	cmd := fmt.Sprintf("openflared --token %s", wrapped)
	if serverURL == "" {
		cmd = fmt.Sprintf("openflared --server-url <SERVER_URL> --token %s", tunnel.AccessToken)
	}
	boundCount, _ := repository.CountProxyRoutesByTunnelID(ctx, tunnel.ID)
	view := buildTunnelView(ctx, tunnel, poolKey, 0, 0, boundCount)
	return &TunnelDeployView{
		Tunnel:         view,
		AccessToken:    tunnel.AccessToken,
		BootstrapToken: wrapped,
		ServerURL:      serverURL,
		DeployCommand:  cmd,
	}, nil
}

func buildTunnelView(
	ctx context.Context,
	tunnel *model.Tunnel,
	poolKey string,
	onlineConnectors int,
	activeAttachments int,
	boundRoutesCount int64,
) TunnelView {
	status := model.TunnelNodeStatusOffline
	switch {
	case tunnel.IsQuarantined():
		status = model.TunnelNodeStatusQuarantined
	case !tunnel.Enabled:
		status = "disabled"
	case onlineConnectors > 0 && activeAttachments > 0:
		status = model.TunnelNodeStatusOnline
	case onlineConnectors > 0:
		status = "degraded"
	}
	return TunnelView{
		ID:                 tunnel.ID,
		TunnelID:           tunnel.TunnelID,
		Name:               tunnel.Name,
		Description:        tunnel.Description,
		PoolID:             tunnel.PoolID,
		OwnerUserID:        tunnel.OwnerUserID,
		RegionID:           tunnel.RegionID,
		PoolKey:            poolKey,
		HARelayCount:       tunnel.HARelayCount,
		PreferredTransport: tunnel.PreferredTransport,
		FallbackTransports: decodeJSONStringSlice(ctx, tunnel.FallbackTransportsJSON),
		ClientProxyURL:     tunnel.ClientProxyURL,
		AllowedTargetCIDRs: decodeJSONStringSlice(ctx, tunnel.AllowedTargetCIDRsJSON),
		BlockedTargetCIDRs: decodeJSONStringSlice(ctx, tunnel.BlockedTargetCIDRsJSON),
		MaxConnectors:      tunnel.MaxConnectors,
		Enabled:            tunnel.Enabled,
		ConfigRevision:     tunnel.ConfigRevision,
		Status:             status,
		OnlineConnectors:   onlineConnectors,
		ActiveAttachments:  activeAttachments,
		BoundRoutesCount:   boundRoutesCount,
		AutoUpdateEnabled:  tunnel.AutoUpdateEnabled,
		UpdateRequested:    tunnel.UpdateRequested,
		UpdateChannel:      tunnel.UpdateChannel,
		UpdateTag:          tunnel.UpdateTag,
		QuarantinedAt:      tunnel.QuarantinedAt,
		QuarantineReason:   tunnel.QuarantineReason,
		Metadata:           decodeJSONObject(ctx, tunnel.MetadataJSON),
		CreatedAt:          tunnel.CreatedAt,
		UpdatedAt:          tunnel.UpdatedAt,
	}
}

func buildConnectorView(ctx context.Context, c *model.TunnelConnector, now time.Time, offlineWindow time.Duration) TunnelConnectorView {
	wsConnected := websocket.IsConnectorConnected(c.ConnectorID)
	var connectedRelays []protocol.TunnelConnectedRelayReport
	if trimmed := strings.TrimSpace(c.ConnectedRelaysJSON); trimmed != "" && trimmed != "[]" {
		if err := json.Unmarshal([]byte(trimmed), &connectedRelays); err != nil {
			connectedRelays = nil
		}
	}
	if connectedRelays == nil {
		connectedRelays = []protocol.TunnelConnectedRelayReport{}
	}
	return TunnelConnectorView{
		ID:              c.ID,
		ConnectorID:     c.ConnectorID,
		TunnelID:        c.TunnelID,
		Hostname:        c.Hostname,
		OSArch:          c.OSArch,
		PublicIP:        c.PublicIP,
		Version:         c.Version,
		EngineVersion:   c.EngineVersion,
		ContractVersion: c.ContractVersion,
		Capabilities:    decodeJSONStringSlice(ctx, c.CapabilitiesJSON),
		AppliedRevision: c.AppliedRevision,
		Status:          c.Status,
		EffectiveStatus: computeConnectorEffectiveStatus(c, wsConnected, now, offlineWindow),
		WSConnected:     wsConnected,
		LastError:       c.LastError,
		ConnectedRelays: connectedRelays,
		Draining:        c.Draining,
		RevokedAt:       c.RevokedAt,
		LastSeenAt:      c.LastSeenAt,
		CreatedAt:       c.CreatedAt,
		UpdatedAt:       c.UpdatedAt,
	}
}

func computeConnectorEffectiveStatus(c *model.TunnelConnector, wsConnected bool, now time.Time, offlineWindow time.Duration) string {
	if c.IsRevoked() {
		return model.TunnelNodeStatusQuarantined
	}
	if c.Draining {
		return model.TunnelNodeStatusDraining
	}
	if wsConnected || (c.LastSeenAt != nil && now.Sub(*c.LastSeenAt) <= offlineWindow) {
		return model.TunnelNodeStatusOnline
	}
	return model.TunnelNodeStatusOffline
}

func buildAttachmentView(att *model.TunnelAttachment, relays map[uint]model.TunnelRelay, edges map[uint]model.OpenFlareNode) TunnelAttachmentView {
	relay := relays[att.RelayID]
	if edge, ok := edges[att.EdgeNodeID]; ok {
		relay.Name, relay.RelayID = edge.Name, edge.NodeID
	}
	return TunnelAttachmentView{
		ID:              att.ID,
		TunnelID:        att.TunnelID,
		ConnectorID:     att.ConnectorID,
		RelayID:         att.RelayID,
		EdgeNodeID:      att.EdgeNodeID,
		PrimaryLink:     att.PrimaryLink,
		RelayName:       relay.Name,
		RelayPublicID:   relay.RelayID,
		ServiceName:     att.ServiceName,
		Transport:       att.Transport,
		State:           att.State,
		RTTMs:           att.RTTMs,
		ActiveStreams:   att.ActiveStreams,
		RelayVerifiedAt: att.RelayVerifiedAt,
		LeaseExpiresAt:  att.LeaseExpiresAt,
		UpdatedAt:       att.UpdatedAt,
	}
}

func loadRelayMap(ctx context.Context) map[uint]model.TunnelRelay {
	relays, err := repository.ListTunnelRelays(ctx)
	if err != nil {
		return map[uint]model.TunnelRelay{}
	}
	out := make(map[uint]model.TunnelRelay, len(relays))
	for _, r := range relays {
		out[r.ID] = r
	}
	return out
}

func loadAttachmentEdges(ctx context.Context, attachments []model.TunnelAttachment) (map[uint]model.OpenFlareNode, error) {
	ids := make([]uint, 0)
	for _, att := range attachments {
		if att.EdgeNodeID != 0 {
			ids = append(ids, att.EdgeNodeID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	nodes, err := repository.ListTunnelAttachmentEdges(ctx, ids)
	if err != nil {
		return nil, err
	}
	result := make(map[uint]model.OpenFlareNode, len(nodes))
	for _, node := range nodes {
		result[node.ID] = node
	}
	return result, nil
}
