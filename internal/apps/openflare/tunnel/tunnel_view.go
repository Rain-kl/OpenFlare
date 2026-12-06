// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// GetTopology returns the global control-plane view of tunnels, connectors, and attachments.
func GetTopology(ctx context.Context) (*TunnelTopologyView, error) {
	tunnels, err := ListTunnels(ctx)
	if err != nil {
		return nil, err
	}
	connectors, err := cptunnel.ListTunnelConnectors(ctx, 0)
	if err != nil {
		return nil, err
	}
	attachments, err := cptunnel.ListTunnelAttachments(ctx, 0, "")
	if err != nil {
		return nil, err
	}

	edgeMap, err := loadAttachmentEdges(ctx, attachments)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	offlineWindow := resolveConnectorOfflineWindow(ctx)

	connectorViews := make([]TunnelConnectorView, 0, len(connectors))
	for i := range connectors {
		connectorViews = append(connectorViews, buildConnectorView(ctx, &connectors[i], now, offlineWindow))
	}
	attViews := make([]TunnelAttachmentView, 0, len(attachments))
	for i := range attachments {
		attViews = append(attViews, buildAttachmentView(&attachments[i], edgeMap))
	}
	return &TunnelTopologyView{
		Tunnels:     tunnels,
		Connectors:  connectorViews,
		Attachments: attViews,
	}, nil
}

func buildTunnelDeployView(ctx context.Context, tunnel *cptunnel.Tunnel) (*TunnelDeployView, error) {
	serverURL := resolveControlPlaneServerURL(ctx)
	wrapped, err := EncodeBootstrapToken(serverURL, bootstrapKindTunnel, tunnel.AccessToken)
	if err != nil {
		wrapped = tunnel.AccessToken
	}
	cmd := fmt.Sprintf("openflared --token %s", wrapped)
	if serverURL == "" {
		cmd = fmt.Sprintf("openflared --server-url <SERVER_URL> --token %s", tunnel.AccessToken)
	}
	boundCount, _ := cpsite.CountRoutesByTunnelID(ctx, tunnel.ID)
	view := buildTunnelView(ctx, tunnel, 0, 0, boundCount)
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
	tunnel *cptunnel.Tunnel,
	onlineConnectors int,
	activeAttachments int,
	boundRoutesCount int64,
) TunnelView {
	status := cptunnel.TunnelNodeStatusOffline
	switch {
	case tunnel.IsQuarantined():
		status = cptunnel.TunnelNodeStatusQuarantined
	case !tunnel.Enabled:
		status = "disabled"
	case onlineConnectors > 0 && activeAttachments > 0:
		status = cptunnel.TunnelNodeStatusOnline
	case onlineConnectors > 0:
		status = "degraded"
	}
	return TunnelView{
		ID:                 tunnel.ID,
		TunnelID:           tunnel.TunnelID,
		Name:               tunnel.Name,
		Description:        tunnel.Description,
		OwnerUserID:        tunnel.OwnerUserID,
		RegionID:           tunnel.RegionID,
		HARelayCount:       tunnel.HARelayCount,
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

func buildConnectorView(ctx context.Context, c *cptunnel.Connector, now time.Time, offlineWindow time.Duration) TunnelConnectorView {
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

func computeConnectorEffectiveStatus(c *cptunnel.Connector, wsConnected bool, now time.Time, offlineWindow time.Duration) string {
	if c.IsRevoked() {
		return cptunnel.TunnelNodeStatusQuarantined
	}
	if c.Draining {
		return cptunnel.TunnelNodeStatusDraining
	}
	if wsConnected || (c.LastSeenAt != nil && now.Sub(*c.LastSeenAt) <= offlineWindow) {
		return cptunnel.TunnelNodeStatusOnline
	}
	return cptunnel.TunnelNodeStatusOffline
}

func buildAttachmentView(att *cptunnel.Attachment, edges map[uint]cpnode.BasicMeta) TunnelAttachmentView {
	edge := edges[att.EdgeNodeID]
	return TunnelAttachmentView{
		ID:              att.ID,
		TunnelID:        att.TunnelID,
		ConnectorID:     att.ConnectorID,
		EdgeNodeID:      att.EdgeNodeID,
		PrimaryLink:     att.PrimaryLink,
		EdgeName:        edge.Name,
		EdgePublicID:    edge.NodeID,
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

func loadAttachmentEdges(ctx context.Context, attachments []cptunnel.Attachment) (map[uint]cpnode.BasicMeta, error) {
	ids := make([]uint, 0)
	for _, att := range attachments {
		if att.EdgeNodeID != 0 {
			ids = append(ids, att.EdgeNodeID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return cpnode.ListBasicMetaByIDs(ctx, ids)
}

func resolveControlPlaneServerURL(ctx context.Context) string {
	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyServerAddress)
	if err != nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(sc.Value), "/")
}

func resolveConnectorOfflineWindow(ctx context.Context) time.Duration {
	ttlSeconds := resolveTunnelLeaseTTLSeconds(ctx)
	hbMs := resolveTunnelHeartbeatMS(ctx)
	window := max(time.Duration(ttlSeconds)*time.Second, time.Duration(hbMs*connectorOfflineHeartbeatMultiplier)*time.Millisecond)
	if window < minConnectorOfflineWindow {
		return minConnectorOfflineWindow
	}
	return window
}
