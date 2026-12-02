// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package topology projects observed network links for the operations console.
package topology

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

const (
	controllerID        = "controller"
	nodeStatusOnline    = "online"
	candidateStatus     = "candidate"
	linkStatusConnected = "connected"
	linkStatusStale     = "stale"
	linkStatusFailed    = "failed"
)

// Node identifies an Edge, executor, relay or connector without credentials.
type Node struct {
	ID             string     `json:"id"`
	RefID          uint       `json:"ref_id"`
	NodeID         string     `json:"node_id,omitempty"`
	Kind           string     `json:"kind"`
	Name           string     `json:"name"`
	Region         string     `json:"region,omitempty"`
	Group          string     `json:"group,omitempty"`
	Status         string     `json:"status"`
	LastSeenAt     *time.Time `json:"last_seen_at,omitempty"`
	Address        string     `json:"address,omitempty"`
	Port           uint16     `json:"port,omitempty"`
	Access         string     `json:"access,omitempty"`
	DiagnosticCode string     `json:"diagnostic_code,omitempty"`
}

// Link describes an observed session or probe link between topology nodes.
type Link struct {
	ID             string     `json:"id"`
	Source         string     `json:"source"`
	Target         string     `json:"target"`
	Protocol       string     `json:"protocol"`
	Status         string     `json:"status"`
	RTTMs          *float64   `json:"rtt_ms,omitempty"`
	ObservedAt     *time.Time `json:"observed_at,omitempty"`
	TunnelID       uint       `json:"tunnel_id,omitempty"`
	Via            string     `json:"via,omitempty"`
	DiagnosticCode string     `json:"diagnostic_code,omitempty"`
	Detail         string     `json:"detail,omitempty"`
}

// Snapshot contains the node inventory and real link observations captured together.
type Snapshot struct {
	CapturedAt time.Time `json:"captured_at"`
	Nodes      []Node    `json:"nodes"`
	Links      []Link    `json:"links"`
}

func read(ctx context.Context) (*Snapshot, error) {
	nodes, err := repository.ListOpenFlareNodes(ctx)
	if err != nil {
		return nil, err
	}
	tunnels, err := tunnel.GetTopology(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pathObs, err := repository.ListComputePathObservations(ctx)
	if err != nil {
		return nil, err
	}
	computeSessions, err := repository.ListComputeEdgeSessions(ctx, now)
	if err != nil {
		return nil, err
	}

	snapshot := &Snapshot{
		CapturedAt: now,
		Nodes:      []Node{{ID: controllerID, Kind: "controller", Name: "OpenFlare", Status: nodeStatusOnline}},
		Links:      []Link{},
	}
	activeObs := filterEligibleComputeObservations(nodes, pathObs)
	snapshot.addNodes(nodes, tunnels, activeObs, computeSessions, now)
	snapshot.addLinks(nodes, tunnels, activeObs, computeSessions, now)
	return snapshot, nil
}

func filterEligibleComputeObservations(nodes []model.OpenFlareNode, pathObs []model.ComputePathObservation) []model.ComputePathObservation {
	nodesByID := make(map[uint]model.OpenFlareNode, len(nodes))
	for _, item := range nodes {
		nodesByID[item.ID] = item
	}
	out := make([]model.ComputePathObservation, 0, len(pathObs))
	for _, obs := range pathObs {
		edge, executor := nodesByID[obs.EdgeNodeID], nodesByID[obs.ComputeNodeID]
		if edge.OwnerUserID == 0 || edge.OwnerUserID != executor.OwnerUserID {
			continue
		}
		switch obs.PathKind {
		case model.ComputePathKindLocalUnix:
			if executor.ComputeInvokeSocket == "" || edge.HostFingerprint == "" || edge.HostFingerprint != executor.HostFingerprint {
				continue
			}
		case model.ComputePathKindEdgeMesh, model.ComputePathKindEdgeIngress:
		default:
			continue
		}
		out = append(out, obs)
	}
	return out
}

func nodeID(kind string, id uint) string {
	return kind + ":" + strconv.FormatUint(uint64(id), 10)
}

func (s *Snapshot) addNodes(
	nodes []model.OpenFlareNode,
	tunnels *tunnel.TunnelTopologyView,
	pathObs []model.ComputePathObservation,
	computeSessions []repository.ComputeEdgeSession,
	now time.Time,
) {
	tunnelNames := make(map[uint]string, len(tunnels.Tunnels))
	for _, item := range tunnels.Tunnels {
		tunnelNames[item.ID] = item.Name
	}

	edgeHosts := make(map[uint64]map[string]bool)
	for _, item := range nodes {
		if (item.NodeType == "edge_node" || item.NodeType == "") &&
			node.StatusAt(&item, now) == nodeStatusOnline &&
			strings.TrimSpace(item.HostFingerprint) != "" {
			if edgeHosts[item.OwnerUserID] == nil {
				edgeHosts[item.OwnerUserID] = make(map[string]bool)
			}
			edgeHosts[item.OwnerUserID][strings.TrimSpace(item.HostFingerprint)] = true
		}
	}

	obsByCompute := make(map[uint][]model.ComputePathObservation)
	for _, obs := range pathObs {
		obsByCompute[obs.ComputeNodeID] = append(obsByCompute[obs.ComputeNodeID], obs)
	}
	sessionsByCompute := make(map[uint][]repository.ComputeEdgeSession)
	for _, att := range computeSessions {
		sessionsByCompute[att.ComputeNodeID] = append(sessionsByCompute[att.ComputeNodeID], att)
	}

	for _, item := range nodes {
		kind := "edge"
		access := ""
		diag := ""
		switch item.NodeType {
		case "edge_node", "":
		case model.OpenFlareComputeNodeType:
			kind = "compute"
			access, diag = computeAccess(item, edgeHosts[item.OwnerUserID], obsByCompute[item.ID], sessionsByCompute[item.ID], now)
		default:
			continue
		}
		s.Nodes = append(s.Nodes, Node{
			ID: nodeID(kind, item.ID), RefID: item.ID, NodeID: item.NodeID, Kind: kind,
			Name: item.Name, Region: item.GeoName,
			Status: node.StatusAt(&item, now), LastSeenAt: item.LastSeenAt,
			Address: item.IP, Access: access, DiagnosticCode: diag,
		})
	}
	for _, relay := range tunnels.Relays {
		s.Nodes = append(s.Nodes, Node{
			ID: nodeID("relay", relay.ID), RefID: relay.ID, Kind: "relay", Name: relay.Name,
			Region: relay.GeoName, Group: relay.PoolKey, Status: relay.EffectiveStatus, LastSeenAt: relay.LastSeenAt,
			Address: relay.PublicAddr, Port: uint16(relay.TransportPort), //nolint:gosec // validated Relay port
		})
	}
	for _, connector := range tunnels.Connectors {
		if connector.Hostname == "" {
			connector.Hostname = connector.ConnectorID
		}
		s.Nodes = append(s.Nodes, Node{
			ID: "connector:" + connector.ConnectorID, RefID: connector.TunnelID,
			Kind: "connector", Name: connector.Hostname, Status: connector.EffectiveStatus, Group: tunnelNames[connector.TunnelID],
			LastSeenAt: connector.LastSeenAt, Address: connector.PublicIP,
		})
	}
}

func computeAccess(
	item model.OpenFlareNode,
	onlineEdgeHosts map[string]bool,
	observations []model.ComputePathObservation,
	attachments []repository.ComputeEdgeSession,
	now time.Time,
) (access string, diag string) {
	bestPriority := 99
	bestAccess := ""
	latestFailDiag := ""
	var latestFailAt time.Time

	for _, obs := range observations {
		if now.Sub(obs.ObservedAt) > model.ComputeObservationStaleWindow {
			continue
		}
		if obs.DiagnosticCode == model.ComputeDiagnosticOK {
			prio := model.ComputePathPriority(obs.PathKind)
			if prio < bestPriority {
				bestPriority = prio
				switch obs.PathKind {
				case model.ComputePathKindLocalUnix:
					bestAccess = "verified_unix"
				case model.ComputePathKindEdgeMesh, model.ComputePathKindEdgeIngress:
					bestAccess = "verified_edge_ingress"
				}
			}
			continue
		}
		if latestFailDiag == "" || obs.ObservedAt.After(latestFailAt) {
			latestFailDiag = obs.DiagnosticCode
			latestFailAt = obs.ObservedAt
		}
	}

	if bestAccess != "" {
		return bestAccess, model.ComputeDiagnosticOK
	}
	if latestFailDiag != "" {
		return latestFailDiag, latestFailDiag
	}

	hasSameHostUnix := strings.TrimSpace(item.HostFingerprint) != "" &&
		onlineEdgeHosts[strings.TrimSpace(item.HostFingerprint)] &&
		strings.TrimSpace(item.ComputeInvokeSocket) != ""
	hasRelay := len(attachments) > 0
	if hasSameHostUnix || hasRelay {
		return candidateStatus, ""
	}
	return model.ComputeDiagnosticNoCandidatePaths, model.ComputeDiagnosticNoCandidatePaths
}

func (s *Snapshot) addLinks(
	nodes []model.OpenFlareNode,
	tunnels *tunnel.TunnelTopologyView,
	pathObs []model.ComputePathObservation,
	computeSessions []repository.ComputeEdgeSession,
	now time.Time,
) {
	edgeIDs := make(map[string]string, len(nodes))
	edgeSeen := make(map[string]*time.Time, len(nodes))
	known := make(map[string]bool, len(s.Nodes))
	for _, item := range s.Nodes {
		known[item.ID] = true
		// Connectors report their sessions through a relay. Their data link is
		// projected below from the verified lease.
		if item.LastSeenAt != nil && item.Kind != "connector" {
			status := linkStatusStale
			if item.Status == nodeStatusOnline || item.Status == "draining" {
				status = linkStatusConnected
			}
			s.Links = append(s.Links, Link{
				ID: controllerID + "-" + item.ID, Source: controllerID, Target: item.ID,
				Protocol: "heartbeat", Status: status, ObservedAt: item.LastSeenAt,
			})
		}
		if item.Kind == "edge" {
			edgeIDs[item.NodeID] = item.ID
		}
	}
	for _, item := range nodes {
		edgeSeen[item.NodeID] = item.OFCPeerLinksAt
	}
	for _, edge := range agent.ObservedOFCGraph(nodes, now) {
		s.Links = append(s.Links, buildOFCLink(edge, edgeIDs, edgeSeen))
	}
	for _, att := range tunnels.Attachments {
		if link, ok := buildTunnelAttachmentLink(att, known, now); ok {
			s.Links = append(s.Links, link)
		}
	}

	s.addObservedComputeEdgeLinks(computeSessions, known, now)
	s.addObservedComputePathLinks(pathObs, known, now)
}

func buildOFCLink(edge protocol.OFCGraphEdge, edgeIDs map[string]string, edgeSeen map[string]*time.Time) Link {
	from, to := edgeIDs[edge.A], edgeIDs[edge.B]
	observed := edgeSeen[edge.A]
	if edgeSeen[edge.B] != nil && (observed == nil || edgeSeen[edge.B].Before(*observed)) {
		observed = edgeSeen[edge.B]
	}
	rtt := float64(edge.RTTMicros) / 1000
	return Link{
		ID: from + "-" + to, Source: from, Target: to, Protocol: "quic", Status: linkStatusConnected, RTTMs: &rtt, ObservedAt: observed,
	}
}

func buildTunnelAttachmentLink(att tunnel.TunnelAttachmentView, known map[string]bool, now time.Time) (Link, bool) {
	from, to := nodeID("relay", att.RelayID), "connector:"+att.ConnectorID
	if !known[from] || !known[to] {
		return Link{}, false
	}
	link := Link{
		ID: fmt.Sprintf("attachment:%d", att.ID), Source: from, Target: to,
		Protocol: att.Transport, Status: linkStatusStale, ObservedAt: att.RelayVerifiedAt, TunnelID: att.TunnelID,
	}
	if att.LeaseExpiresAt != nil && att.LeaseExpiresAt.After(now) {
		link.Status = candidateStatus
		if att.State == model.TunnelAttachmentStateActive && att.RelayVerifiedAt != nil {
			link.Status = linkStatusConnected
			if att.RTTMs > 0 {
				rtt := float64(att.RTTMs)
				link.RTTMs = &rtt
			}
		}
	}
	return link, true
}

func (s *Snapshot) addObservedComputeEdgeLinks(
	attachments []repository.ComputeEdgeSession,
	known map[string]bool,
	now time.Time,
) {
	for _, att := range attachments {
		from, to := nodeID("edge", att.EdgeNodeID), nodeID("compute", att.ComputeNodeID)
		if !known[from] || !known[to] || !hasComputeRelayEvidence(att) {
			continue
		}
		status, diag := computeRelayLinkStatus(att, now)
		var rttPtr *float64
		if att.RTTMs > 0 && status != linkStatusFailed {
			rtt := float64(att.RTTMs)
			rttPtr = &rtt
		}
		s.Links = append(s.Links, Link{
			ID:             fmt.Sprintf("compute-ingress:%d:%d", att.EdgeNodeID, att.ComputeNodeID),
			Source:         from,
			Target:         to,
			Protocol:       model.TunnelTransportNoise,
			Status:         status,
			RTTMs:          rttPtr,
			ObservedAt:     att.ObservedAt,
			DiagnosticCode: diag,
			Detail:         att.LastError,
		})
	}
}

func hasComputeRelayEvidence(att repository.ComputeEdgeSession) bool {
	return att.ObservedAt != nil || att.LastError != "" || att.RelayVerified || att.ComputeVerified
}

func computeRelayLinkStatus(att repository.ComputeEdgeSession, now time.Time) (string, string) {
	if att.LastError != "" {
		return linkStatusFailed, model.ComputeDiagnosticConnectionFailed
	}
	if (att.RelayVerified || att.ComputeVerified) && att.LeaseExpiresAt.After(now) {
		if att.ObservedAt == nil || now.Sub(*att.ObservedAt) <= model.ComputeObservationFreshWindow {
			return linkStatusConnected, model.ComputeDiagnosticOK
		}
	}
	return linkStatusStale, model.ComputeDiagnosticOK
}

func (s *Snapshot) addObservedComputePathLinks(
	observations []model.ComputePathObservation,
	known map[string]bool,
	now time.Time,
) {

	for _, obs := range observations {
		from := nodeID("edge", obs.EdgeNodeID)
		computeTarget := nodeID("compute", obs.ComputeNodeID)
		if !known[from] || !known[computeTarget] {
			continue
		}
		status := observedLinkStatus(obs, now)
		observedAt := obs.ObservedAt
		var rttPtr *float64
		if obs.RTTMs > 0 {
			rtt := obs.RTTMs
			rttPtr = &rtt
		}

		proto := "quic"
		if obs.PathKind == model.ComputePathKindEdgeIngress {
			proto = "noise"
		}
		if obs.PathKind == model.ComputePathKindLocalUnix {
			proto = "unix"
		}
		s.Links = append(s.Links, Link{
			ID:             fmt.Sprintf("compute-path:%d:%d:%s", obs.EdgeNodeID, obs.ComputeNodeID, obs.PathKind),
			Source:         from,
			Target:         computeTarget,
			Protocol:       proto,
			Status:         status,
			RTTMs:          rttPtr,
			ObservedAt:     &observedAt,
			DiagnosticCode: obs.DiagnosticCode,
			Detail:         obs.Detail,
		})
	}

}

func observedLinkStatus(obs model.ComputePathObservation, now time.Time) string {
	if obs.DiagnosticCode != model.ComputeDiagnosticOK {
		return linkStatusFailed
	}
	if now.Sub(obs.ObservedAt) <= model.ComputeObservationFreshWindow {
		return linkStatusConnected
	}
	return linkStatusStale
}
