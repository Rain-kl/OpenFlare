// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package topology projects observed network links for the operations console.
package topology

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/agent"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/node"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
)

const candidateStatus = "candidate"

// Node identifies an Edge, executor, relay or connector without credentials.
type Node struct {
	ID         string     `json:"id"`
	RefID      uint       `json:"ref_id"`
	NodeID     string     `json:"node_id,omitempty"`
	Kind       string     `json:"kind"`
	Name       string     `json:"name"`
	Region     string     `json:"region,omitempty"`
	Group      string     `json:"group,omitempty"`
	Status     string     `json:"status"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	Address    string     `json:"address,omitempty"`
	Port       uint16     `json:"port,omitempty"`
	Access     string     `json:"access,omitempty"`
}

// Link describes an observed session or a configured connection candidate.
type Link struct {
	ID         string     `json:"id"`
	Source     string     `json:"source"`
	Target     string     `json:"target"`
	Protocol   string     `json:"protocol"`
	Status     string     `json:"status"`
	RTTMs      *float64   `json:"rtt_ms,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
	TunnelID   uint       `json:"tunnel_id,omitempty"`
}

// Snapshot contains the node inventory and link observations captured together.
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
	snapshot := &Snapshot{CapturedAt: now, Nodes: []Node{}, Links: []Link{}}
	snapshot.addNodes(nodes, tunnels, now)
	snapshot.addLinks(nodes, tunnels, now)
	return snapshot, nil
}

func nodeID(kind string, id uint) string {
	return kind + ":" + strconv.FormatUint(uint64(id), 10)
}

func (s *Snapshot) addNodes(nodes []model.OpenFlareNode, tunnels *tunnel.TunnelTopologyView, now time.Time) {
	bound := make(map[uint]tunnel.TunnelView)
	tunnelNames := make(map[uint]string, len(tunnels.Tunnels))
	for _, item := range tunnels.Tunnels {
		tunnelNames[item.ID] = item.Name
		if item.ComputeNodeID != nil {
			bound[*item.ComputeNodeID] = item
		}
	}
	for _, item := range nodes {
		kind := "edge"
		access := ""
		switch item.NodeType {
		case "edge_node", "":
		case model.OpenFlareComputeNodeType:
			kind = "compute"
			access = computeAccess(item, bound[item.ID])
		default:
			continue
		}
		s.Nodes = append(s.Nodes, Node{
			ID: nodeID(kind, item.ID), RefID: item.ID, NodeID: item.NodeID, Kind: kind,
			Name: item.Name, Region: item.GeoName, Group: item.NetworkGroup,
			Status: node.StatusAt(&item, now), LastSeenAt: item.LastSeenAt,
			Address: item.IP, Access: access,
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

func computeAccess(item model.OpenFlareNode, bound tunnel.TunnelView) string {
	if item.ComputeDirectURL != "" && item.HasCapability(protocol.ComputeDirectCapability) {
		return candidateStatus
	}
	if bound.ActiveAttachments > 0 && bound.Enabled && bound.QuarantinedAt == nil {
		return candidateStatus
	}
	if bound.ID != 0 {
		return "waiting_tunnel"
	}
	if item.ComputeDirectURL != "" {
		return "waiting_direct"
	}
	return "unconfigured"
}

func (s *Snapshot) addLinks(nodes []model.OpenFlareNode, tunnels *tunnel.TunnelTopologyView, now time.Time) {
	edgeIDs := make(map[string]string, len(nodes))
	edgeSeen := make(map[string]*time.Time, len(nodes))
	known := make(map[string]bool, len(s.Nodes))
	for _, item := range s.Nodes {
		known[item.ID] = true
		if item.Kind == "edge" {
			edgeIDs[item.NodeID] = item.ID
		}
	}
	for _, item := range nodes {
		edgeSeen[item.NodeID] = item.OFCPeerLinksAt
	}
	for _, edge := range agent.ObservedOFCGraph(nodes, now) {
		from, to := edgeIDs[edge.A], edgeIDs[edge.B]
		observed := edgeSeen[edge.A]
		if edgeSeen[edge.B].Before(*observed) {
			observed = edgeSeen[edge.B]
		}
		rtt := float64(edge.RTTMicros) / 1000
		s.Links = append(s.Links, Link{
			ID: from + "-" + to, Source: from, Target: to, Protocol: "quic", Status: "connected", RTTMs: &rtt, ObservedAt: observed,
		})
	}
	for _, att := range tunnels.Attachments {
		from, to := nodeID("relay", att.RelayID), "connector:"+att.ConnectorID
		if !known[from] || !known[to] {
			continue
		}
		link := Link{
			ID: fmt.Sprintf("attachment:%d", att.ID), Source: from, Target: to,
			Protocol: att.Transport, Status: "stale", ObservedAt: att.RelayVerifiedAt, TunnelID: att.TunnelID,
		}
		if att.LeaseExpiresAt != nil && att.LeaseExpiresAt.After(now) {
			link.Status = candidateStatus
			if att.State == model.TunnelAttachmentStateActive && att.RelayVerifiedAt != nil {
				link.Status = "connected"
				if att.RTTMs > 0 {
					rtt := float64(att.RTTMs)
					link.RTTMs = &rtt
				}
			}
		}
		s.Links = append(s.Links, link)
	}
	computeByTunnel := make(map[uint]uint)
	for _, item := range tunnels.Tunnels {
		if item.ComputeNodeID != nil && item.Enabled && item.QuarantinedAt == nil {
			computeByTunnel[item.ID] = *item.ComputeNodeID
		}
	}
	for _, connector := range tunnels.Connectors {
		executor := nodeID("compute", computeByTunnel[connector.TunnelID])
		if known[executor] {
			from := "connector:" + connector.ConnectorID
			s.Links = append(s.Links, Link{
				ID: from + "-" + executor, Source: from, Target: executor,
				Protocol: "unix", Status: candidateStatus, TunnelID: connector.TunnelID,
			})
		}
	}
}
