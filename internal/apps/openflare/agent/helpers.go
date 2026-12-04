// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	openrestyStatusHealthy   = "healthy"
	openrestyStatusUnhealthy = "unhealthy"
	openrestyStatusUnknown   = "unknown"
	releaseChannelStable     = "stable"
	randomTokenBytes         = 16
	maxDatabaseTextLength    = 16000

	defaultAgentHeartbeatInterval = 3000 // 默认心跳间隔 3 秒（毫秒）
	enginePingora                 = "pingora"
	engineOpenResty               = "openresty"
	nodeTypeEdge                  = "edge_node"
	unspecifiedNodeIP             = "0.0.0.0"
)

func newRandomToken() (string, error) {
	buf := make([]byte, randomTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func newServerNodeID() (string, error) {
	token, err := newRandomToken()
	if err != nil {
		return "", err
	}
	return "node-" + token, nil
}

func normalizeOpenrestyStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case openrestyStatusHealthy:
		return openrestyStatusHealthy
	case openrestyStatusUnhealthy:
		return openrestyStatusUnhealthy
	default:
		return openrestyStatusUnknown
	}
}

func normalizeNodePayload(payload protocol.NodePayload) protocol.NodePayload {
	payload.Name = strings.TrimSpace(payload.Name)
	payload.IP = strings.TrimSpace(payload.IP)
	payload.Version = strings.TrimSpace(payload.Version)
	payload.ExtVersion = strings.TrimSpace(payload.ExtVersion)
	payload.CurrentVersion = strings.TrimSpace(payload.CurrentVersion)
	payload.LastError = truncateForDatabase(payload.LastError, maxDatabaseTextLength)
	payload.OpenrestyStatus = normalizeOpenrestyStatus(payload.OpenrestyStatus)
	payload.OpenrestyMessage = truncateForDatabase(payload.OpenrestyMessage, maxDatabaseTextLength)
	payload.Engine = normalizeEngine(payload.Engine)
	if payload.ContractVersion < 0 {
		payload.ContractVersion = 0
	}
	normalizeEdgeHealthPayload(&payload)
	return payload
}

func normalizeEdgeHealthPayload(payload *protocol.NodePayload) {
	if payload == nil || payload.EdgeHealth == nil {
		return
	}
	if s := strings.TrimSpace(payload.EdgeHealth.Status); s != "" && (payload.OpenrestyStatus == "" || payload.OpenrestyStatus == openrestyStatusUnknown) {
		payload.OpenrestyStatus = normalizeOpenrestyStatus(s)
	}
	if m := strings.TrimSpace(payload.EdgeHealth.Message); m != "" && payload.OpenrestyMessage == "" {
		payload.OpenrestyMessage = truncateForDatabase(m, maxDatabaseTextLength)
	}
	payload.EdgeHealth.Connections = max(payload.EdgeHealth.Connections, 0)
	payload.EdgeHealth.Status = payload.OpenrestyStatus
	payload.EdgeHealth.Message = payload.OpenrestyMessage
}

func normalizeEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case enginePingora:
		return enginePingora
	default:
		return engineOpenResty
	}
}

func validateNodePayload(payload protocol.NodePayload) error {
	if payload.IP == "" {
		return errPayload(errIPRequired)
	}
	if net.ParseIP(payload.IP) == nil {
		return errPayload(errIPInvalid)
	}
	if payload.Version == "" {
		return errPayload(errAgentVersionRequired)
	}
	if payload.Engine != enginePingora {
		return errPayload(errPingoraNodeRequired)
	}
	if payload.ContractVersion != edgeconfig.ContractVersion || payload.ConfigSyncVersion != protocol.EdgeConfigSyncVersion {
		return errPayload(errPingoraContractUnsupported)
	}
	return nil
}

type payloadError string

func (e payloadError) Error() string { return string(e) }

func errPayload(message string) error { return payloadError(message) }

func applyNodeRuntime(ctx context.Context, node *model.OpenFlareNode, payload protocol.NodePayload, preserveName bool) {
	if !preserveName || strings.TrimSpace(node.Name) == "" {
		if strings.TrimSpace(payload.Name) != "" {
			node.Name = strings.TrimSpace(payload.Name)
		}
	}
	previousIP := strings.TrimSpace(node.IP)
	if !node.IPManualOverride {
		node.IP = strings.TrimSpace(payload.IP)
	}
	if strings.TrimSpace(node.IP) != previousIP {
		node.ASN = 0
		node.ASNOrg = ""
	}
	node.Version = strings.TrimSpace(payload.Version)
	node.ExtVersion = strings.TrimSpace(payload.ExtVersion)
	node.Engine = normalizeEngine(payload.Engine)
	node.ContractVersion = payload.ContractVersion
	updateNodeCapability(ctx, node, model.EdgeUpdateCapability, payload.EdgeUpdateSupported)
	updateNodeCapability(ctx, node, protocol.ComputeExecutorCapability, payload.ComputeExecutorSupported)
	report := payload.TunnelIngress
	updateNodeCapability(ctx, node, protocol.TunnelIngressCapability, report != nil)
	updateNodeCapability(ctx, node, protocol.ComputeEdgeIngressCapability, report != nil && report.ComputeSupported)
	node.TunnelIngressLivePort = 0
	if report != nil && report.Port == node.TunnelIngressPort {
		node.TunnelIngressLivePort = report.Port
	}
	applyOFCPeerAndCapabilities(ctx, node, payload.OFCPeer)
	node.OpenrestyStatus = normalizeOpenrestyStatus(payload.OpenrestyStatus)
	node.OpenrestyMessage = truncateForDatabase(payload.OpenrestyMessage, maxDatabaseTextLength)
	if payload.EdgeHealth != nil {
		node.OpenrestyConnections = max(payload.EdgeHealth.Connections, 0)
	}
	node.Status = nodeStatusOnline
	node.CurrentVersion = strings.TrimSpace(payload.CurrentVersion)
	now := time.Now()
	node.LastSeenAt = &now
	applyComputeHostOnboarding(node, payload, preserveName)
	applyComputeCapacity(ctx, node, payload)
	node.LastError = truncateForDatabase(payload.LastError, maxDatabaseTextLength)
	if !node.GeoManualOverride {
		ofgeoip.ApplyNodeGeoFromIP(ctx, node, node.IP)
	}
	if repository.IsNetworkQualityEnabled(ctx) {
		netintel.EnrichNodeASN(node)
	}
}

func applyOFCPeerAndCapabilities(ctx context.Context, node *model.OpenFlareNode, peer *protocol.OFCPeerAdvertisement) {
	applyOFCPeer(ctx, node, peer)
	hasPeer := node.OFCPeerPort != 0 && peer != nil
	updateNodeCapability(ctx, node, ofcProbeCapability, hasPeer && peer.ProbeSupported)
	updateNodeCapability(ctx, node, ofcTopologyCapability, hasPeer && peer.TopologySupported)
	updateNodeCapability(ctx, node, ofcTopologyGraphCapability, hasPeer && peer.TopologyGraphSupported)
	updateNodeCapability(ctx, node, ofcThreeHopRevision, hasPeer && peer.ThreeHopSupported)
	updateNodeCapability(ctx, node, protocol.EdgeMeshComputeCapability, hasPeer && peer.ComputeSupported)
}

func applyComputeHostOnboarding(node *model.OpenFlareNode, payload protocol.NodePayload, preserveName bool) {
	if fp := strings.TrimSpace(payload.HostFingerprint); fp != "" {
		node.HostFingerprint = fp
	}
	if sock := strings.TrimSpace(payload.ComputeInvokeSocket); sock != "" || preserveName {
		node.ComputeInvokeSocket = sock
	}
}

func truncateForDatabase(value string, maxVal int) string {
	if maxVal <= 0 {
		return ""
	}
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= maxVal {
		return string(runes)
	}
	return string(runes[:maxVal])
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

func updateNodeCapability(ctx context.Context, node *model.OpenFlareNode, capability string, supported bool) {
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
	heartbeatInterval, _ := repository.GetIntByKey(ctx, model.ConfigKeyAgentHeartbeatInterval)
	if heartbeatInterval <= 0 {
		heartbeatInterval = defaultAgentHeartbeatInterval
	}
	return &protocol.AgentSettings{HeartbeatInterval: heartbeatInterval, RestartEdgeNow: restartEdgeNow}
}

func normalizeApplyLogPayload(payload protocol.ApplyLogPayload) protocol.ApplyLogPayload {
	payload.NodeID = strings.TrimSpace(payload.NodeID)
	payload.Version = strings.TrimSpace(payload.Version)
	payload.Result = strings.ToLower(strings.TrimSpace(payload.Result))
	payload.Message = truncateForDatabase(strings.TrimSpace(payload.Message), maxDatabaseTextLength)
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
func LoadHeartbeatNode(ctx context.Context, authNode *model.OpenFlareNode) (*model.OpenFlareNode, error) {
	if authNode == nil {
		return nil, newAgentError(http.StatusNotFound, errNodeNotFound)
	}
	current, err := repository.GetOpenFlareNodeByAccessToken(ctx, authNode.AccessToken)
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
func RefreshAccessTokenCache(_ context.Context, node *model.OpenFlareNode) {
	if node == nil {
		return
	}
	tokenCache.storeNode(node.AccessToken, cloneNode(node))
}

func cloneNode(node *model.OpenFlareNode) *model.OpenFlareNode {
	if node == nil {
		return nil
	}
	cloned := *node
	return &cloned
}
