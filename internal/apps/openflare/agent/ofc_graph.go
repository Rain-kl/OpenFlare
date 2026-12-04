// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

const ofcGraphKey = "ofc-graph.v1"
const ofcTwoHopRevision = "two-hop.v1"
const ofcThreeHopRevision = "three-hop.v1"
const ofcTopologyGraphCapability = "ofc-topology-graph.v1"

func describeOFCGraph(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	since := time.Now().UTC().Add(-ofcPeerLifetime)
	if node.OFCPeerPort == 0 || node.OFCPeerLinksJSON == "" || !ofcEligible(node) ||
		node.OFCPeerLinksAt == nil || node.OFCPeerLinksAt.Before(since) {
		return nil, nil
	}
	if node.HasCapability(ofcThreeHopRevision) {
		return describeOFCThreeHopGraph(ctx, node, since)
	}
	window, err := repository.ListOpenFlareOFCGraphWindow(ctx, node, since)
	if err != nil {
		return nil, err
	}
	window = sortedOFCGraphWindow(window, node)
	twoHop := node.HasCapability(ofcTopologyGraphCapability)
	revision := ""
	if twoHop {
		revision = ofcTwoHopRevision
	}
	edges := confirmedOFCEdges(window, since, twoHop)
	if adaptiveOFC(ctx, node) && node.HasCapability(ofcTopologyGraphCapability) {
		edges, err = adaptiveOFCGraph(ctx, node, window, edges, since, twoHop)
		if err != nil {
			return nil, err
		}
	}
	resource, err := inlineResource(edges, revision)
	return map[string]configResource{ofcGraphKey: resource}, err
}

func sortedOFCGraphWindow(window []model.OpenFlareNode, node *model.OpenFlareNode) []model.OpenFlareNode {
	window = append(window, *node)
	slices.SortFunc(window, func(a, b model.OpenFlareNode) int { return strings.Compare(a.NodeID, b.NodeID) })
	return window
}

type ofcGraphMember struct {
	node  model.OpenFlareNode
	links map[string]protocol.OFCLinkObservation
}

func newOFCGraphMember(node model.OpenFlareNode, since time.Time) ofcGraphMember {
	member := ofcGraphMember{node: node}
	if isPublicNodeIP(node.IP) && node.OFCPeerLinksAt != nil && !node.OFCPeerLinksAt.Before(since) {
		member.links = observedOFCLinks(node)
	}
	return member
}

func confirmedOFCGraphEdge(from, to ofcGraphMember, twoHop bool) (protocol.OFCGraphEdge, bool) {
	outbound, hasOutbound := from.links[to.node.NodeID]
	inbound, hasInbound := to.links[from.node.NodeID]
	if !hasOutbound || !hasInbound || outbound.ConnectionID != inbound.ConnectionID || outbound.Backbone != inbound.Backbone {
		return protocol.OFCGraphEdge{}, false
	}
	expiry := *from.node.OFCPeerLinksAt
	if to.node.OFCPeerLinksAt.Before(expiry) {
		expiry = *to.node.OFCPeerLinksAt
	}
	edge := protocol.OFCGraphEdge{
		A: from.node.NodeID, B: to.node.NodeID, ConnectionID: outbound.ConnectionID,
		RTTMicros: max(outbound.RTTMicros, inbound.RTTMicros), ValidUntilUnix: expiry.Add(ofcPeerLifetime).Unix(),
		Backbone: outbound.Backbone,
		Tunnel:   pairSupportsOFC(from.node, to.node, protocol.TunnelIngressCapability),
	}
	if twoHop {
		edge.ACertificate = resourceDigest(from.node.OFCPeerCertificate)
		edge.BCertificate = resourceDigest(to.node.OFCPeerCertificate)
		edge.Compute = pairSupportsOFC(from.node, to.node, protocol.EdgeMeshComputeCapability)
	}
	return edge, true
}

func confirmedOFCEdges(window []model.OpenFlareNode, since time.Time, twoHop bool) []protocol.OFCGraphEdge {
	members := make([]ofcGraphMember, len(window))
	for i, node := range window {
		members[i] = newOFCGraphMember(node, since)
	}
	edges := make([]protocol.OFCGraphEdge, 0, len(window)*repository.OFCNeighborsPerSide)
	for i, from := range members {
		end := min(len(window), i+1+repository.OFCNeighborsPerSide)
		for j := i + 1; j < end; j++ {
			if edge, ok := confirmedOFCGraphEdge(from, members[j], twoHop); ok {
				edges = append(edges, edge)
			}
		}
	}
	return edges
}

func observedOFCLinks(node model.OpenFlareNode) map[string]protocol.OFCLinkObservation {
	var links []protocol.OFCLinkObservation
	if json.Unmarshal([]byte(node.OFCPeerLinksJSON), &links) != nil || len(links) > maxOFCReports {
		return nil
	}
	result := make(map[string]protocol.OFCLinkObservation, len(links))
	for _, link := range links {
		if !link.Probe && !link.Staging && !link.Backbone && validOFCLinkObservation(node.NodeID, link) {
			result[link.NodeID] = link
		}
	}
	return result
}

// ObservedOFCGraph returns live QUIC data links acknowledged by both peers within the same owner.
// This is an inventory projection. It does not change forwarding authorization.
func ObservedOFCGraph(nodes []model.OpenFlareNode, now time.Time) []protocol.OFCGraphEdge {
	members := collectObservedOFCMembers(nodes, now)
	var edges []protocol.OFCGraphEdge
	for from, member := range members {
		for to := range member.links {
			if from >= to {
				continue
			}
			peer, ok := members[to]
			if !ok || peer.node.OwnerUserID != member.node.OwnerUserID {
				continue
			}
			if edge, ok := confirmedOFCGraphEdge(member, peer, false); ok {
				edges = append(edges, edge)
			}
		}
	}
	slices.SortFunc(edges, func(a, b protocol.OFCGraphEdge) int {
		if a.A == b.A {
			return strings.Compare(a.B, b.B)
		}
		return strings.Compare(a.A, b.A)
	})
	return edges
}

func collectObservedOFCMembers(nodes []model.OpenFlareNode, now time.Time) map[string]ofcGraphMember {
	members := make(map[string]ofcGraphMember, len(nodes))
	for _, node := range nodes {
		if node.NodeType != nodeTypeEdge || node.OwnerUserID == 0 || node.IsQuarantined() ||
			node.OFCPeerLinksAt == nil || !node.OFCPeerLinksAt.After(now.Add(-ofcPeerLifetime)) {
			continue
		}
		var samples []protocol.OFCLinkObservation
		if json.Unmarshal([]byte(node.OFCPeerLinksJSON), &samples) != nil || len(samples) > maxOFCReports {
			continue
		}
		member := ofcGraphMember{node: node, links: make(map[string]protocol.OFCLinkObservation, len(samples))}
		for _, sample := range samples {
			if !sample.Probe && !sample.Staging && !sample.Backbone && validOFCLinkObservation(node.NodeID, sample) {
				member.links[sample.NodeID] = sample
			}
		}
		members[node.NodeID] = member
	}
	return members
}
