// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	edgeTunnelTargetBase = protocol.EdgeAttachmentTargetBase
	tunnelEdgeFreshness  = time.Minute
	tunnelEdgeNodeType   = "edge_node"
	tunnelEdgeEngine     = "pingora"
	tunnelTransportUDP   = "udp"
)

func edgeTunnelKeys(node *model.OpenFlareNode) (string, string, error) {
	mac := hmac.New(sha256.New, []byte(node.AccessToken))
	mac.Write([]byte("openflare/tunnel-ingress/noise/v1"))
	key, err := ecdh.X25519().NewPrivateKey(mac.Sum(nil))
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(key.Bytes()), base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

// DescribeEdgeTunnelIngress returns the single-port server configuration for one Edge.
func DescribeEdgeTunnelIngress(ctx context.Context, node *model.OpenFlareNode) (*protocol.TunnelIngressConfig, error) {
	if node == nil || node.OwnerUserID == 0 || node.NodeType != tunnelEdgeNodeType || node.Engine != tunnelEdgeEngine ||
		node.IsQuarantined() || node.TunnelIngressPort == 0 || !node.HasCapability(protocol.TunnelIngressCapability) {
		return nil, nil
	}
	priv, pub, err := edgeTunnelKeys(node)
	if err != nil {
		return nil, err
	}
	rows, err := repository.ListEdgeAuthorizedTunnelAttachments(ctx, node, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	services := make([]protocol.RelayServiceSpec, 0, len(rows))
	attached := make([]uint, 0, len(rows))
	for _, att := range rows {
		attached = append(attached, att.TunnelID)
		services = append(services, protocol.RelayServiceSpec{
			ServiceName: att.ServiceName, ServiceType: "http_ingress", TunnelID: att.TunnelID,
			ConnectorID: att.ConnectorID, Token: att.SessionToken, Transport: att.Transport,
			// Lease verification does not change the Rathole config.
			State: model.TunnelAttachmentStateActive,
		})
	}
	l4, err := repository.ListEdgeTunnelServices(ctx, node, attached)
	if err != nil {
		return nil, err
	}
	type listener struct {
		protocol string
		port     int
	}
	used := map[listener]bool{{model.TunnelTransportTCP, int(node.TunnelIngressPort)}: true}
	if node.OFCPeerListenPort != 0 {
		used[listener{tunnelTransportUDP, int(node.OFCPeerListenPort)}] = true
	}
	for i := range l4 {
		svc := &l4[i]
		key := listener{svc.ServiceType, svc.ListenPort}
		if used[key] {
			logger.ErrorF(ctx, "[Tunnel] edge L4 service port conflict skipped: node=%s tunnel_id=%d service_id=%d service_type=%s listen_port=%d",
				node.NodeID, svc.TunnelID, svc.ID, svc.ServiceType, svc.ListenPort)
			continue
		}
		used[key] = true
		tun := model.Tunnel{ID: svc.TunnelID, TunnelID: svc.TunnelPublicID, AccessToken: svc.TunnelToken}
		services = append(services, l4ServiceSpec(&tun, &svc.TunnelService, model.TunnelTransportNoise))
	}
	if node.HasCapability(protocol.ComputeEdgeIngressCapability) {
		attachments, err := repository.ListComputeEdgeAttachments(ctx, node.OwnerUserID, node.ID, time.Now().UTC(), time.Time{})
		if err != nil {
			return nil, err
		}
		services = append(services, computeAttachmentServices(attachments)...)
	}
	return &protocol.TunnelIngressConfig{Port: node.TunnelIngressPort, NoisePrivateKey: priv, NoisePublicKey: pub, Services: services}, nil
}

// VerifyEdgeTunnelReport records proofs for attachments belonging to the authenticated Edge.
func VerifyEdgeTunnelReport(ctx context.Context, node *model.OpenFlareNode, report *protocol.TunnelIngressReport, now time.Time) (bool, error) {
	if node.OwnerUserID == 0 || node.NodeType != tunnelEdgeNodeType || node.TunnelIngressPort == 0 || report == nil {
		return false, nil
	}
	var proofs []repository.VerifiedAttachmentProof
	var computeProofs map[string]struct{ RTTMs, ActiveStreams int64 }
	if node.TunnelIngressPort == report.Port {
		proofs, computeProofs = collectVerifiedAttachmentProofs(report.VerifiedAttachments)
	}
	ttl := time.Duration(resolveTunnelLeaseTTLSeconds(ctx)) * time.Second
	changed, err := repository.ReconcileEdgeTunnelAttachments(ctx, node.ID, proofs, now, ttl)
	if err != nil {
		return false, err
	}
	if changed {
		notifyVerifiedEdgeAttachmentChange(ctx, node.ID)
	}
	if !node.HasCapability(protocol.ComputeEdgeIngressCapability) {
		return changed, nil
	}
	computeChanged, err := repository.UpdateRelayHeartbeatComputeStates(ctx, edgeTunnelTargetBase+node.ID, now, computeProofs)
	return changed || computeChanged, err
}

func notifyVerifiedEdgeAttachmentChange(ctx context.Context, edgeNodeID uint) {
	websocket.NotifyTunnelRelayChanged(ctx, "")
	attachments, err := repository.ListTunnelAttachments(ctx, 0, 0, "")
	if err != nil {
		return
	}
	notified := make(map[uint]struct{})
	for _, att := range attachments {
		if att.EdgeNodeID != edgeNodeID {
			continue
		}
		if _, seen := notified[att.TunnelID]; seen {
			continue
		}
		notified[att.TunnelID] = struct{}{}
		websocket.NotifyTunnelChanged(ctx, att.TunnelID)
	}
}

func listeningTunnelEdges(ctx context.Context, ownerID uint64, now time.Time) ([]model.OpenFlareNode, map[string][]model.NodeTagSummary, error) {
	nodes, err := repository.ListListeningTunnelEdges(ctx, ownerID, now.Add(-tunnelEdgeFreshness))
	if err != nil {
		return nil, nil, err
	}
	nodes = slices.DeleteFunc(nodes, func(node model.OpenFlareNode) bool {
		return !usableIngressAddress(&node) || !node.HasCapability(protocol.TunnelIngressCapability)
	})
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.NodeID)
	}
	tags, err := repository.ListNodeTagSummariesByNodeIDs(ctx, ids)
	return nodes, tags, err
}

func usableIngressAddress(node *model.OpenFlareNode) bool {
	ip, err := netip.ParseAddr(node.IP)
	return err == nil && !ip.IsUnspecified() && !ip.IsMulticast() && node.ID < edgeTunnelTargetBase
}

func isEdgeIngressReady(node *model.OpenFlareNode, now time.Time) bool {
	return node != nil &&
		node.NodeType == tunnelEdgeNodeType &&
		node.Engine == tunnelEdgeEngine &&
		!node.IsQuarantined() &&
		usableIngressAddress(node) &&
		node.HasCapability(protocol.TunnelIngressCapability) &&
		node.TunnelIngressPort != 0 &&
		node.TunnelIngressLivePort == node.TunnelIngressPort &&
		node.LastSeenAt != nil &&
		now.Sub(*node.LastSeenAt) <= tunnelEdgeFreshness
}

func normalizeHostAddr(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	unbracketed := strings.Trim(trimmed, "[]")
	if addr, err := netip.ParseAddr(unbracketed); err == nil {
		return addr.Unmap().String()
	}
	return strings.ToLower(unbracketed)
}

func sameRelayAndEdgeHost(relay *model.TunnelRelay, edge *model.OpenFlareNode) bool {
	if relay == nil || edge == nil {
		return false
	}
	if strings.TrimSpace(relay.ColocatedEdgeNodeID) != "" &&
		strings.TrimSpace(relay.ColocatedEdgeNodeID) == strings.TrimSpace(edge.NodeID) {
		return true
	}
	rIP := normalizeHostAddr(relay.PublicAddr)
	eIP := normalizeHostAddr(edge.IP)
	return rIP != "" && eIP != "" && rIP == eIP
}

func loadActiveVerifiedEdgeAttachments(ctx context.Context, now time.Time) (map[[2]uint]struct{}, error) {
	rows, err := repository.ListActiveVerifiedAttachments(ctx, now)
	if err != nil {
		return nil, err
	}
	verified := make(map[[2]uint]struct{}, len(rows))
	for _, att := range rows {
		if att.EdgeNodeID != 0 && att.State == model.TunnelAttachmentStateActive && att.RelayVerifiedAt != nil {
			verified[[2]uint{att.TunnelID, att.EdgeNodeID}] = struct{}{}
		}
	}
	return verified, nil
}

func edgeInTunnelRegion(tun *model.Tunnel, node *model.OpenFlareNode, tags []model.NodeTagSummary) bool {
	if tun.RegionID == nil || tun.OwnerUserID == 0 || tun.OwnerUserID != node.OwnerUserID {
		return false
	}
	return *tun.RegionID == 0 || slices.ContainsFunc(tags, func(tag model.NodeTagSummary) bool {
		return tag.TagID == *tun.RegionID && tag.Kind == model.NodeTagRegion && tag.OwnerUserID == tun.OwnerUserID
	})
}

func connectorEdgeCandidates(ctx context.Context, tun *model.Tunnel, now time.Time) ([]protocol.TunnelRelayCandidate, error) {
	nodes, tags, err := listeningTunnelEdges(ctx, tun.OwnerUserID, now)
	if err != nil {
		return nil, err
	}
	candidates := make([]protocol.TunnelRelayCandidate, 0, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		if !edgeInTunnelRegion(tun, node, tags[node.NodeID]) {
			continue
		}
		candidate, err := edgeIngressCandidate(node)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

// ComputeEdgeCandidates lists same-owner Edge listeners accepting Compute attachments.
func ComputeEdgeCandidates(ctx context.Context, ownerID uint64, now time.Time) ([]protocol.TunnelRelayCandidate, error) {
	nodes, err := repository.ListListeningTunnelEdges(ctx, ownerID, now.Add(-tunnelEdgeFreshness))
	if err != nil {
		return nil, err
	}
	var candidates []protocol.TunnelRelayCandidate
	for i := range nodes {
		node := &nodes[i]
		if !usableIngressAddress(node) || !node.HasCapability(protocol.ComputeEdgeIngressCapability) {
			continue
		}
		candidate, err := edgeIngressCandidate(node)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

func edgeIngressCandidate(node *model.OpenFlareNode) (protocol.TunnelRelayCandidate, error) {
	_, key, err := edgeTunnelKeys(node)
	return protocol.TunnelRelayCandidate{
		ID: edgeTunnelTargetBase + node.ID, RelayID: node.NodeID, Name: node.Name, PublicAddr: node.IP,
		TransportPort: int(node.TunnelIngressPort), SupportedTransports: []string{model.TunnelTransportNoise},
		NoisePublicKey: key, Weight: 100,
	}, err
}

func attachmentTarget(att model.TunnelAttachment) uint {
	if att.EdgeNodeID != 0 {
		return edgeTunnelTargetBase + att.EdgeNodeID
	}
	return att.RelayID
}

func negotiateEdgeAttachment(tun *model.Tunnel, connectorID string, candidate protocol.TunnelRelayCandidate, want protocol.TunnelDesiredAttachment, previous map[uint]model.TunnelAttachment, expire time.Time) (model.TunnelAttachment, protocol.TunnelConnectorAttachmentGrant, error) {
	if want.Transport != "" && want.Transport != model.TunnelTransportNoise {
		return model.TunnelAttachment{}, protocol.TunnelConnectorAttachmentGrant{}, newValidationError(errRelayTransportsInvalid)
	}
	prev, exists := previous[candidate.ID]
	session, state, err := resolveAttachmentSession(prev, exists && prev.LeaseExpiresAt != nil && prev.LeaseExpiresAt.After(time.Now()))
	if err != nil {
		return model.TunnelAttachment{}, protocol.TunnelConnectorAttachmentGrant{}, err
	}
	fingerprint := sha256.Sum256([]byte(session))
	service := fmt.Sprintf("http_t%d_%x", tun.ID, fingerprint[:12])
	var verifiedAt *time.Time
	if state == model.TunnelAttachmentStateActive {
		verifiedAt = prev.RelayVerifiedAt
	}
	return model.TunnelAttachment{
		TunnelID: tun.ID, ConnectorID: connectorID, EdgeNodeID: candidate.ID - edgeTunnelTargetBase,
		ServiceName: service, SessionToken: session, Transport: model.TunnelTransportNoise, State: state,
		RTTMs: max(0, want.RTTMs), RelayVerifiedAt: verifiedAt, LeaseExpiresAt: &expire,
	}, protocol.TunnelConnectorAttachmentGrant{
		RelayID: candidate.ID, RelayPublicID: candidate.RelayID, ServiceName: service,
		SessionToken: session, Transport: model.TunnelTransportNoise, State: state, LeaseExpiresAtUnix: expire.Unix(),
	}, nil
}
