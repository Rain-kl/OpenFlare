// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	edgeStatusHealthy     = "healthy"
	edgeStatusUnhealthy   = "unhealthy"
	edgeStatusUnknown     = "unknown"
	releaseChannelStable  = "stable"
	maxDatabaseTextLength = 16000

	defaultAgentHeartbeatInterval = 3000 // 默认心跳间隔 3 秒（毫秒）
	enginePingora                 = "pingora"
	nodeTypeEdge                  = "edge_node"
	accessReceiptCapability       = "access-log-receipts-v1"
	unspecifiedNodeIP             = "0.0.0.0"
)

func normalizeEdgeStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case edgeStatusHealthy:
		return edgeStatusHealthy
	case edgeStatusUnhealthy:
		return edgeStatusUnhealthy
	default:
		return edgeStatusUnknown
	}
}

func normalizeNodePayload(payload protocol.NodePayload) protocol.NodePayload {
	payload.Name = strings.TrimSpace(payload.Name)
	payload.IP = strings.TrimSpace(payload.IP)
	payload.Version = strings.TrimSpace(payload.Version)
	payload.CurrentVersion = strings.TrimSpace(payload.CurrentVersion)
	payload.LastError = truncateForDatabase(payload.LastError, maxDatabaseTextLength)
	payload.EdgeStatus = normalizeEdgeStatus(payload.EdgeStatus)
	payload.EdgeMessage = truncateForDatabase(payload.EdgeMessage, maxDatabaseTextLength)
	payload.Engine = normalizeEngine(payload.Engine)
	if payload.ContractVersion < 0 {
		payload.ContractVersion = 0
	}
	return payload
}

func normalizeEngine(engine string) string {
	return strings.ToLower(strings.TrimSpace(engine))
}

func validateEdgeReport(payload protocol.NodePayload) error {
	if payload.SchemaVersion != protocol.EdgeSchemaVersion {
		return newAgentValidationError(errEdgeSchemaUnsupported)
	}
	if !validAccessBatches(payload.AccessLogBatches) {
		return newAgentValidationError(errAccessBatchInvalid)
	}
	return validateNodePayload(payload)
}

func validateNodePayload(payload protocol.NodePayload) error {
	if payload.IP == "" {
		return newAgentValidationError(errIPRequired)
	}
	if net.ParseIP(payload.IP) == nil {
		return newAgentValidationError(errIPInvalid)
	}
	if payload.Version == "" {
		return newAgentValidationError(errAgentVersionRequired)
	}
	if payload.Engine != enginePingora {
		return newAgentValidationError(errPingoraNodeRequired)
	}
	if payload.ContractVersion != edgeconfig.ContractVersion || payload.ConfigSyncVersion != protocol.EdgeConfigSyncVersion {
		return newAgentValidationError(errPingoraContractUnsupported)
	}
	return nil
}

func applyNodeRuntime(ctx context.Context, node *cpnode.OpenFlareNode, payload protocol.NodePayload, preserveName bool) {
	if !preserveName || strings.TrimSpace(node.Name) == "" {
		if strings.TrimSpace(payload.Name) != "" {
			node.Name = strings.TrimSpace(payload.Name)
		}
	}
	families := payload.ListenerFamilies
	updateNodeCapability(ctx, node, cpnode.ListenerReport, families != nil)
	updateNodeCapability(ctx, node, cpnode.ListenerIPv4, families != nil && families[0])
	updateNodeCapability(ctx, node, cpnode.ListenerIPv6, families != nil && families[1])
	updateNodeCapability(ctx, node, cpnode.IPv4Expired, families != nil && payload.IPv4ProbeExpired)
	previousIP := strings.TrimSpace(node.IP)
	if !node.IPManualOverride {
		node.IP = strings.TrimSpace(payload.IP)
		override := node.IPv4Override
		if strings.Contains(node.IP, ":") {
			override = node.IPv6Override
		}
		if override != "" {
			node.IP, node.IPManualOverride = override, true
		}
	}
	if strings.TrimSpace(node.IP) != previousIP {
		node.ASN = 0
		node.ASNOrg = ""
	}
	node.Version = strings.TrimSpace(payload.Version)
	if node.NodeType == nodeTypeEdge {
		node.ExtVersion = payload.Engine
	}
	node.Engine = normalizeEngine(payload.Engine)
	node.ContractVersion = payload.ContractVersion
	updateNodeCapability(ctx, node, accessReceiptCapability, payload.AccessLogBatches != nil)
	updateNodeCapability(ctx, node, cpnode.EdgeUpdateCapability, payload.EdgeUpdateSupported)
	updateNodeCapability(ctx, node, protocol.ComputeExecutorCapability, payload.ComputeExecutorSupported)
	report := payload.TunnelIngress
	updateNodeCapability(ctx, node, protocol.TunnelIngressCapability, report != nil)
	updateNodeCapability(ctx, node, protocol.TunnelIngressProbeCapability, report != nil && report.ProbeSupported)
	updateNodeCapability(ctx, node, protocol.ComputeEdgeIngressCapability, report != nil && report.ComputeSupported)
	node.TunnelIngressLivePort = 0
	if report != nil && report.Port == node.TunnelIngressPort {
		node.TunnelIngressLivePort = report.Port
	}
	applyOFCPeerAndCapabilities(ctx, node, payload.OFCPeer)
	node.EdgeStatus = normalizeEdgeStatus(payload.EdgeStatus)
	node.EdgeMessage = truncateForDatabase(payload.EdgeMessage, maxDatabaseTextLength)
	if payload.EdgeConnections != nil {
		node.EdgeConnections = max(*payload.EdgeConnections, 0)
	}
	node.Status = nodeStatusOnline
	node.CurrentVersion = strings.TrimSpace(payload.CurrentVersion)
	now := time.Now().UTC()
	node.LastSeenAt = &now
	applyComputeHostOnboarding(node, payload, preserveName)
	applyComputeCapacity(ctx, node, payload)
	node.LastError = truncateForDatabase(payload.LastError, maxDatabaseTextLength)
	if !node.GeoManualOverride {
		ofgeoip.ApplyNodeGeoFromIP(ctx, node, node.IP)
	}
	if settings.IsNetworkQualityEnabled(ctx) {
		netintel.EnrichNodeASN(node)
	}
}

func applyOFCPeerAndCapabilities(ctx context.Context, node *cpnode.OpenFlareNode, peer *protocol.OFCPeerAdvertisement) {
	applyOFCPeer(ctx, node, peer)
	hasPeer := node.OFCPeerPort != 0 && peer != nil
	updateNodeCapability(ctx, node, protocol.EdgeMeshComputeCapability, hasPeer && peer.ComputeSupported)
}

func applyComputeHostOnboarding(node *cpnode.OpenFlareNode, payload protocol.NodePayload, preserveName bool) {
	if fp := strings.TrimSpace(payload.HostFingerprint); fp != "" {
		node.HostFingerprint = fp
	}
	if sock := strings.TrimSpace(payload.ComputeInvokeSocket); sock != "" || preserveName {
		node.ComputeInvokeSocket = sock
	}
}

func truncateForDatabase(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	value = strings.TrimSpace(value)
	if len(value) > maxRunes {
		for i := range value {
			if maxRunes == 0 {
				value = value[:i]
				break
			}
			maxRunes--
		}
	}
	if !utf8.ValidString(value) {
		return string([]rune(value))
	}
	// A short field must not retain its original URI or discarded suffix.
	return strings.Clone(value)
}

func resolveReportedNodeIP(reportedIP string, remoteAddr string) string {
	reported := normalizeIP(reportedIP)
	remote := normalizeRemoteAddr(remoteAddr)
	if isPublicNodeIP(reported) {
		return reported
	}
	if isPublicNodeIP(remote) {
		return remote
	}
	return unspecifiedNodeIP
}

func normalizeIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	host := raw
	if strings.Contains(raw, ":") {
		if h, _, err := net.SplitHostPort(raw); err == nil {
			host = h
		}
	}
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

func normalizeRemoteAddr(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return normalizeIP(remoteAddr)
	}
	return normalizeIP(host)
}

func isPublicNodeIP(raw string) bool {
	return iputil.IsPublicRoutableString(raw)
}

func updateNodeCapability(ctx context.Context, node *cpnode.OpenFlareNode, capability string, supported bool) {
	if node.HasCapability(capability) == supported {
		return
	}
	var capabilities []string
	if node.CapabilitiesJSON != "" {
		if err := json.Unmarshal([]byte(node.CapabilitiesJSON), &capabilities); err != nil {
			logger.WarnF(ctx, "cannot decode Edge node capabilities: node_id=%s error=%v", node.NodeID, err)
			capabilities = nil
		}
	}
	if supported {
		capabilities = append(capabilities, capability)
	} else {
		capabilities = slices.DeleteFunc(capabilities, func(value string) bool { return value == capability })
	}
	encoded, err := json.Marshal(capabilities)
	if err != nil {
		logger.WarnF(ctx, "cannot encode Edge node capabilities: node_id=%s error=%v", node.NodeID, err)
		return
	}
	node.CapabilitiesJSON = string(encoded)
}

func buildAgentSettings(ctx context.Context, restartEdgeNow bool) *protocol.AgentSettings {
	heartbeatInterval, _ := settings.GetIntByKey(ctx, model.ConfigKeyAgentHeartbeatInterval)
	if heartbeatInterval <= 0 {
		heartbeatInterval = defaultAgentHeartbeatInterval
	}
	return &protocol.AgentSettings{HeartbeatInterval: heartbeatInterval, RestartEdgeNow: restartEdgeNow}
}

func normalizeApplyLogPayload(payload protocol.ApplyLogPayload) protocol.ApplyLogPayload {
	payload.NodeID = strings.TrimSpace(payload.NodeID)
	payload.Version = strings.TrimSpace(payload.Version)
	payload.Result = strings.ToLower(strings.TrimSpace(payload.Result))
	payload.Message = truncateForDatabase(payload.Message, maxDatabaseTextLength)
	payload.Checksum = strings.TrimSpace(payload.Checksum)
	payload.MainConfigChecksum = strings.TrimSpace(payload.MainConfigChecksum)
	payload.RouteConfigChecksum = strings.TrimSpace(payload.RouteConfigChecksum)
	payload.Engine = normalizeEngine(payload.Engine)
	payload.PayloadChecksum = strings.TrimSpace(payload.PayloadChecksum)
	if payload.ReleaseSequence < 0 {
		payload.ReleaseSequence = 0
	}
	return payload
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "unique")
}

// LoadHeartbeatNode reads current admin settings without renewing stale cached settings.
func LoadHeartbeatNode(ctx context.Context, authNode *cpnode.OpenFlareNode) (*cpnode.OpenFlareNode, error) {
	if authNode == nil {
		return nil, newAgentError(http.StatusNotFound, errNodeNotFound)
	}
	current, err := cpnode.GetNodeByAccessToken(ctx, authNode.AccessToken)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, newAgentError(http.StatusNotFound, errNodeNotFound)
	}
	if err != nil {
		return nil, err
	}
	if current.ID != authNode.ID || current.NodeType != authNode.NodeType {
		return nil, newAgentError(http.StatusNotFound, errNodeNotFound)
	}
	return current, nil
}

// RefreshAccessTokenCache updates the in-memory node cache after heartbeat mutations.
func RefreshAccessTokenCache(_ context.Context, node *cpnode.OpenFlareNode) {
	if node == nil {
		return
	}
	tokenCache.storeNode(node.AccessToken, cloneNode(node))
}

func cloneNode(node *cpnode.OpenFlareNode) *cpnode.OpenFlareNode {
	if node == nil {
		return nil
	}
	cloned := *node
	return &cloned
}
