// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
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
	return protocol.DeriveEdgeTunnelNoiseKeypair(node.AccessToken)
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
	rows, err := cptunnel.ListEdgeAuthorizedTunnelAttachments(ctx, node, time.Now().UTC())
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
			State: cptunnel.TunnelAttachmentStateActive,
		})
	}
	l4, err := cptunnel.ListEdgeTunnelServices(ctx, node, attached)
	if err != nil {
		return nil, err
	}
	type listener struct {
		protocol string
		port     int
	}
	used := map[listener]bool{{cptunnel.TunnelTransportTCP, int(node.TunnelIngressPort)}: true}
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
		tun := cptunnel.Tunnel{ID: svc.TunnelID, TunnelID: svc.TunnelPublicID, AccessToken: svc.TunnelToken}
		services = append(services, l4ServiceSpec(&tun, &svc.TunnelService, cptunnel.TunnelTransportNoise))
	}
	if node.HasCapability(protocol.ComputeEdgeIngressCapability) {
		attachments, err := cpcompute.ListEdgeAttachments(ctx, node.OwnerUserID, node.ID, time.Now().UTC(), time.Time{})
		if err != nil {
			return nil, err
		}
		services = append(services, computeAttachmentServices(attachments)...)
	}
	return &protocol.TunnelIngressConfig{Port: node.TunnelIngressPort, NoisePrivateKey: priv, NoisePublicKey: pub, Services: services}, nil
}

// VerifyEdgeTunnelReport records proofs for attachments belonging to the authenticated Edge.
func VerifyEdgeTunnelReport(ctx context.Context, node *model.OpenFlareNode, report *protocol.TunnelIngressReport, now time.Time) (bool, error) {
	now = now.UTC()
	if node.OwnerUserID == 0 || node.NodeType != tunnelEdgeNodeType || node.TunnelIngressPort == 0 || report == nil {
		return false, nil
	}
	var proofs []cptunnel.VerifiedAttachmentProof
	var computeProofs map[string]struct{ RTTMs, ActiveStreams int64 }
	if node.TunnelIngressPort == report.Port {
		proofs, computeProofs = collectVerifiedAttachmentProofs(report.VerifiedAttachments)
	}
	changed, err := cptunnel.ReconcileEdgeTunnelAttachments(ctx, node.ID, proofs, now)
	if err != nil || !node.HasCapability(protocol.ComputeEdgeIngressCapability) {
		return changed, err
	}
	computeChanged, err := cpcompute.RecordEdgeHeartbeatComputeStates(ctx, node.ID, now, computeProofs)
	return changed || computeChanged, err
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

func edgeInTunnelRegion(tun *cptunnel.Tunnel, node *model.OpenFlareNode, tags []model.NodeTagSummary) bool {
	if tun.RegionID == nil || tun.OwnerUserID == 0 || tun.OwnerUserID != node.OwnerUserID {
		return false
	}
	return *tun.RegionID == 0 || slices.ContainsFunc(tags, func(tag model.NodeTagSummary) bool {
		return tag.TagID == *tun.RegionID && tag.Kind == model.NodeTagRegion && tag.OwnerUserID == tun.OwnerUserID
	})
}

func tunnelRegionEdges(ctx context.Context, tun *cptunnel.Tunnel, now time.Time, includeNoiseKey bool) ([]cpnode.TunnelIngressEdge, error) {
	if tun.RegionID == nil || tun.OwnerUserID == 0 {
		return nil, nil
	}
	nodes, err := cpnode.ListTunnelIngressEdges(ctx, tun.OwnerUserID, now, includeNoiseKey)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(nodes, func(node cpnode.TunnelIngressEdge) bool {
		return !node.InRegion(*tun.RegionID)
	}), nil
}

func connectorEdgeCandidates(ctx context.Context, tun *cptunnel.Tunnel, now time.Time) ([]protocol.TunnelRelayCandidate, error) {
	nodes, err := tunnelRegionEdges(ctx, tun, now, true)
	if err != nil {
		return nil, err
	}
	candidates := make([]protocol.TunnelRelayCandidate, 0, len(nodes))
	for _, node := range nodes {
		candidates = append(candidates, protocol.TunnelRelayCandidate{
			ID: edgeTunnelTargetBase + node.ID, RelayID: node.NodeID, Name: node.Name, PublicAddr: node.IP,
			TransportPort: int(node.Port), SupportedTransports: []string{cptunnel.TunnelTransportNoise},
			NoisePublicKey: node.NoisePublicKey, Weight: 100,
		})
	}
	return candidates, nil
}

func attachmentTarget(att cptunnel.Attachment) uint {
	return edgeTunnelTargetBase + att.EdgeNodeID
}
func negotiateEdgeAttachment(tun *cptunnel.Tunnel, connectorID string, candidate protocol.TunnelRelayCandidate, want protocol.TunnelDesiredAttachment, previous map[uint]cptunnel.Attachment, expire time.Time) (cptunnel.Attachment, protocol.TunnelConnectorAttachmentGrant, error) {
	if want.Transport != "" && want.Transport != cptunnel.TunnelTransportNoise {
		return cptunnel.Attachment{}, protocol.TunnelConnectorAttachmentGrant{}, newValidationError(errTunnelTransportUnsupported)
	}
	prev, exists := previous[candidate.ID]
	session, state, err := resolveAttachmentSession(prev, exists && prev.LeaseExpiresAt != nil && prev.LeaseExpiresAt.After(time.Now().UTC()))
	if err != nil {
		return cptunnel.Attachment{}, protocol.TunnelConnectorAttachmentGrant{}, err
	}
	fingerprint := sha256.Sum256([]byte(session))
	service := fmt.Sprintf("http_t%d_%x", tun.ID, fingerprint[:12])
	var verifiedAt *time.Time
	if state == cptunnel.TunnelAttachmentStateActive {
		verifiedAt = prev.RelayVerifiedAt
	}
	return cptunnel.Attachment{
			TunnelID: tun.ID, ConnectorID: connectorID, EdgeNodeID: candidate.ID - edgeTunnelTargetBase,
			ServiceName: service, SessionToken: session, Transport: cptunnel.TunnelTransportNoise, State: state,
			RTTMs: max(0, want.RTTMs), RelayVerifiedAt: verifiedAt, LeaseExpiresAt: &expire,
		}, protocol.TunnelConnectorAttachmentGrant{
			RelayID: candidate.ID, RelayPublicID: candidate.RelayID, ServiceName: service,
			SessionToken: session, Transport: cptunnel.TunnelTransportNoise, State: state, LeaseExpiresAtUnix: expire.Unix(),
		}, nil
}

func collectVerifiedAttachmentProofs(items []protocol.RelayVerifiedAttachment) ([]cptunnel.VerifiedAttachmentProof, map[string]struct{ RTTMs, ActiveStreams int64 }) {
	proofs := make([]cptunnel.VerifiedAttachmentProof, 0, len(items))
	computeProofs := make(map[string]struct{ RTTMs, ActiveStreams int64 })
	for _, item := range items {
		serviceName := strings.TrimSpace(item.ServiceName)
		connectorID := strings.TrimSpace(item.ConnectorID)
		if strings.HasPrefix(serviceName, cpcompute.ComputeRelayServicePrefix) || strings.HasPrefix(connectorID, "compute:") {
			if serviceName != "" {
				computeProofs[serviceName] = struct{ RTTMs, ActiveStreams int64 }{
					RTTMs:         int64(item.RTTMs),
					ActiveStreams: int64(item.ActiveStreams),
				}
			}
			continue
		}
		if connectorID == "" {
			continue
		}
		proofs = append(proofs, cptunnel.VerifiedAttachmentProof{
			ConnectorID:   connectorID,
			ServiceName:   serviceName,
			RTTMs:         item.RTTMs,
			ActiveStreams: item.ActiveStreams,
		})
	}
	return proofs, computeProofs
}

func computeAttachmentServices(attachments []cpcompute.EdgeSession) []protocol.RelayServiceSpec {
	out := make([]protocol.RelayServiceSpec, 0, len(attachments))
	for _, att := range attachments {
		if att.SessionToken == "" || att.ComputeCallKey == "" {
			continue
		}
		out = append(out, protocol.RelayServiceSpec{
			ServiceName:    att.ServiceName,
			ServiceType:    protocol.ComputeIngressService,
			ComputeNodeID:  att.ComputeNodeID,
			ConnectorID:    fmt.Sprintf("compute:%d", att.ComputeNodeID),
			Token:          att.SessionToken,
			Transport:      cptunnel.TunnelTransportNoise,
			State:          cptunnel.TunnelAttachmentStateActive,
			ComputeCallKey: att.ComputeCallKey,
		})
	}
	return out
}

func l4ServiceSpec(tun *cptunnel.Tunnel, svc *cptunnel.Service, transport string) protocol.RelayServiceSpec {
	return protocol.RelayServiceSpec{
		ServiceName: l4ServiceName(svc.ID, svc.TunnelID), ServiceType: svc.ServiceType,
		TunnelID: tun.ID, TunnelPublicID: tun.TunnelID, Token: deriveL4ServiceToken(tun, svc),
		Transport: transport, ListenPort: svc.ListenPort, State: cptunnel.TunnelAttachmentStateActive,
	}
}

func l4ServiceName(serviceID, tunnelID uint) string {
	return fmt.Sprintf("l4_t%d_s%d", tunnelID, serviceID)
}

func deriveL4ServiceToken(tun *cptunnel.Tunnel, svc *cptunnel.Service) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", tun.AccessToken, tun.ID, svc.ID)))
	return "l4_" + hex.EncodeToString(sum[:16])
}
