// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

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
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	controllerID        = "controller"
	nodeStatusOnline    = "online"
	candidateStatus     = "candidate"
	linkStatusConnected = "connected"
	linkStatusStale     = "stale"
	linkStatusFailed    = "failed"
)

// NodeTag describes the display identity of an assigned node tag.
type NodeTag struct {
	TagID uint   `json:"tag_id"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// Node identifies an Edge, executor or connector without credentials.
type Node struct {
	ID             string     `json:"id"`
	RefID          uint       `json:"ref_id"`
	NodeID         string     `json:"node_id,omitempty"`
	Kind           string     `json:"kind"`
	Name           string     `json:"name"`
	Region         string     `json:"region,omitempty"`
	Group          string     `json:"group,omitempty"`
	Tags           []NodeTag  `json:"tags,omitempty"`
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

// Read returns a point-in-time topology snapshot without credentials.
func Read(ctx context.Context) (*Snapshot, error) {
	return read(ctx)
}

func read(ctx context.Context) (*Snapshot, error) {
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	tunnels, err := tunnel.GetTopology(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pathObs, err := cpobs.ListComputePathObservations(ctx)
	if err != nil {
		return nil, err
	}
	computeSessions, err := cpcompute.ListAllEdgeSessions(ctx, now)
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
	ids := make([]string, 0, len(nodes))
	owners := make(map[string]uint64, len(nodes))
	for _, item := range nodes {
		owners[item.NodeID] = item.OwnerUserID
	}
	for _, item := range snapshot.Nodes {
		if item.NodeID != "" {
			ids = append(ids, item.NodeID)
		}
	}
	tags, err := cpnode.ListTagSummariesByNodeIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range snapshot.Nodes {
		item := &snapshot.Nodes[i]
		for _, tag := range tags[item.NodeID] {
			if tag.OwnerUserID != owners[item.NodeID] {
				continue
			}
			item.Tags = append(item.Tags, NodeTag{TagID: tag.TagID, Kind: tag.Kind, Name: tag.Name})
		}
	}
	snapshot.addLinks(nodes, tunnels, activeObs, computeSessions, now)
	return snapshot, nil
}

func filterEligibleComputeObservations(nodes []cpnode.OpenFlareNode, pathObs []cpobs.ComputePathObservation) []cpobs.ComputePathObservation {
	nodesByID := make(map[uint]cpnode.OpenFlareNode, len(nodes))
	for _, item := range nodes {
		nodesByID[item.ID] = item
	}
	out := make([]cpobs.ComputePathObservation, 0, len(pathObs))
	for _, obs := range pathObs {
		edge, executor := nodesByID[obs.EdgeNodeID], nodesByID[obs.ComputeNodeID]
		if edge.OwnerUserID == 0 || edge.OwnerUserID != executor.OwnerUserID {
			continue
		}
		switch obs.PathKind {
		case cpobs.ComputePathKindLocalUnix:
			if executor.ComputeInvokeSocket == "" || edge.HostFingerprint == "" || edge.HostFingerprint != executor.HostFingerprint {
				continue
			}
		case cpobs.ComputePathKindEdgeMesh, cpobs.ComputePathKindEdgeIngress:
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
	nodes []cpnode.OpenFlareNode,
	tunnels *tunnel.TunnelTopologyView,
	pathObs []cpobs.ComputePathObservation,
	computeSessions []cpcompute.EdgeSession,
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

	obsByCompute := make(map[uint][]cpobs.ComputePathObservation)
	for _, obs := range pathObs {
		obsByCompute[obs.ComputeNodeID] = append(obsByCompute[obs.ComputeNodeID], obs)
	}
	sessionsByCompute := make(map[uint][]cpcompute.EdgeSession)
	for _, att := range computeSessions {
		sessionsByCompute[att.ComputeNodeID] = append(sessionsByCompute[att.ComputeNodeID], att)
	}

	for _, item := range nodes {
		kind := "edge"
		access := ""
		diag := ""
		switch item.NodeType {
		case "edge_node", "":
		case cpnode.OpenFlareComputeNodeType:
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
	item cpnode.OpenFlareNode,
	onlineEdgeHosts map[string]bool,
	observations []cpobs.ComputePathObservation,
	attachments []cpcompute.EdgeSession,
	now time.Time,
) (access string, diag string) {
	bestPriority := 99
	bestAccess := ""
	latestFailDiag := ""
	var latestFailAt time.Time

	for _, obs := range observations {
		if now.Sub(obs.ObservedAt) > cpobs.ComputeObservationStaleWindow {
			continue
		}
		if obs.DiagnosticCode == cpobs.ComputeDiagnosticOK {
			prio := cpobs.ComputePathPriority(obs.PathKind)
			if prio < bestPriority {
				bestPriority = prio
				switch obs.PathKind {
				case cpobs.ComputePathKindLocalUnix:
					bestAccess = "verified_unix"
				case cpobs.ComputePathKindEdgeMesh, cpobs.ComputePathKindEdgeIngress:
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
		return bestAccess, cpobs.ComputeDiagnosticOK
	}
	if latestFailDiag != "" {
		return latestFailDiag, latestFailDiag
	}

	hasSameHostUnix := strings.TrimSpace(item.HostFingerprint) != "" &&
		onlineEdgeHosts[strings.TrimSpace(item.HostFingerprint)] &&
		strings.TrimSpace(item.ComputeInvokeSocket) != ""
	hasEdgeIngress := len(attachments) > 0
	if hasSameHostUnix || hasEdgeIngress {
		return candidateStatus, ""
	}
	return cpobs.ComputeDiagnosticNoCandidatePaths, cpobs.ComputeDiagnosticNoCandidatePaths
}

func (s *Snapshot) addLinks(
	nodes []cpnode.OpenFlareNode,
	tunnels *tunnel.TunnelTopologyView,
	pathObs []cpobs.ComputePathObservation,
	computeSessions []cpcompute.EdgeSession,
	now time.Time,
) {
	edgeIDs := make(map[string]string, len(nodes))
	edgeSeen := make(map[string]*time.Time, len(nodes))
	known := make(map[string]bool, len(s.Nodes))
	for _, item := range s.Nodes {
		known[item.ID] = true
		// Connectors report their sessions through an Edge. Their data link is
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
	from, to := nodeID("edge", att.EdgeNodeID), "connector:"+att.ConnectorID
	if !known[from] || !known[to] {
		return Link{}, false
	}
	link := Link{
		ID: fmt.Sprintf("attachment:%d", att.ID), Source: from, Target: to,
		Protocol: att.Transport, Status: linkStatusStale, ObservedAt: att.RelayVerifiedAt, TunnelID: att.TunnelID,
	}
	if att.LeaseExpiresAt != nil && att.LeaseExpiresAt.After(now) {
		link.Status = candidateStatus
		if att.State == cptunnel.TunnelAttachmentStateActive && att.RelayVerifiedAt != nil {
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
	attachments []cpcompute.EdgeSession,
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
			Protocol:       cptunnel.TunnelTransportNoise,
			Status:         status,
			RTTMs:          rttPtr,
			ObservedAt:     att.ObservedAt,
			DiagnosticCode: diag,
			Detail:         att.LastError,
		})
	}
}

func hasComputeRelayEvidence(att cpcompute.EdgeSession) bool {
	return att.ObservedAt != nil || att.LastError != "" || att.RelayVerified || att.ComputeVerified
}

func computeRelayLinkStatus(att cpcompute.EdgeSession, now time.Time) (string, string) {
	if att.LastError != "" {
		return linkStatusFailed, cpobs.ComputeDiagnosticConnectionFailed
	}
	if (att.RelayVerified || att.ComputeVerified) && att.LeaseExpiresAt.After(now) {
		if att.ObservedAt == nil || now.Sub(*att.ObservedAt) <= cpobs.ComputeObservationFreshWindow {
			return linkStatusConnected, cpobs.ComputeDiagnosticOK
		}
	}
	return linkStatusStale, cpobs.ComputeDiagnosticOK
}

func (s *Snapshot) addObservedComputePathLinks(
	observations []cpobs.ComputePathObservation,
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
		if obs.PathKind == cpobs.ComputePathKindEdgeIngress {
			proto = "noise"
		}
		if obs.PathKind == cpobs.ComputePathKindLocalUnix {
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

func observedLinkStatus(obs cpobs.ComputePathObservation, now time.Time) string {
	if obs.DiagnosticCode != cpobs.ComputeDiagnosticOK {
		return linkStatusFailed
	}
	if now.Sub(obs.ObservedAt) <= cpobs.ComputeObservationFreshWindow {
		return linkStatusConnected
	}
	return linkStatusStale
}
