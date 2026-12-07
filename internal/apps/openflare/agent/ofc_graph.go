// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	ofcGraphKey     = "ofc-graph.v1"
	ofcLSDBRevision = "spf.v1"
	ofcLSDBTTLSecs  = 45
)

func describeOFCGraph(ctx context.Context, node *cpnode.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	snapshot, err := getOrBuildMeshSnapshot(ctx, node)
	if err != nil {
		return nil, err
	}
	lsdb := protocol.MeshLSDB{
		Version: snapshot.lsdbVersion,
		TTLSecs: ofcLSDBTTLSecs,
		Edges:   snapshot.lsdbEdges,
	}
	resource, err := inlineResource(lsdb, ofcLSDBRevision)
	return map[string]configResource{ofcGraphKey: resource}, err
}

type ofcGraphMember struct {
	node  cpnode.OpenFlareNode
	links map[string]protocol.OFCLinkObservation
}

func buildQuantizedLSDBEdges(nodes []cpnode.OpenFlareNode, now time.Time) []protocol.OFCGraphEdge {
	since := now.Add(-ofcPeerLifetime)
	members := collectObservedOFCMembers(nodes, now, false)
	edges := make([]protocol.OFCGraphEdge, 0, len(nodes)*2)
	for _, member := range members {
		fromID := member.node.NodeID
		if member.node.OFCPeerLinksAt == nil || member.node.OFCPeerLinksAt.Before(since) {
			continue
		}
		for toID := range member.links {
			if fromID >= toID {
				continue
			}
			peer, ok := members[toID]
			if !ok {
				continue
			}
			if edge, ok := confirmedOFCGraphEdge(member, peer, true); ok {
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

func confirmedOFCGraphEdge(from, to ofcGraphMember, includeAuth bool) (protocol.OFCGraphEdge, bool) {
	outbound, hasOutbound := from.links[to.node.NodeID]
	inbound, hasInbound := to.links[from.node.NodeID]
	if !hasOutbound || !hasInbound {
		return protocol.OFCGraphEdge{}, false
	}
	rttMicros := quantize5ms(max(outbound.RTTMicros, inbound.RTTMicros))
	edge := protocol.OFCGraphEdge{
		A:         from.node.NodeID,
		B:         to.node.NodeID,
		RTTMicros: rttMicros,
		Cache:     true,
		Compute:   pairSupportsOFC(from.node, to.node, protocol.EdgeMeshComputeCapability),
		Tunnel:    pairSupportsOFC(from.node, to.node, protocol.TunnelIngressCapability),
	}
	if from.node.OFCPeerLinksAt != nil && to.node.OFCPeerLinksAt != nil {
		expiry := *from.node.OFCPeerLinksAt
		if to.node.OFCPeerLinksAt.Before(expiry) {
			expiry = *to.node.OFCPeerLinksAt
		}
		edge.ValidUntilUnix = expiry.Add(ofcPeerLifetime).Unix()
	}
	if includeAuth {
		edge.ACertificate = resourceDigest(from.node.OFCPeerCertificate)
		edge.BCertificate = resourceDigest(to.node.OFCPeerCertificate)
	}
	return edge, true
}

func pairSupportsOFC(a, b cpnode.OpenFlareNode, capability string) bool {
	return a.HasCapability(capability) && b.HasCapability(capability)
}

func quantize5ms(rttMicros uint64) uint64 {
	if rttMicros == 0 {
		return 0
	}
	const quantum = 5_000
	return ((rttMicros + quantum - 1) / quantum) * quantum
}

// ObservedOFCGraph returns live mesh links acknowledged by both peers within the same owner.
// This is an inventory projection. It does not change forwarding authorization.
func ObservedOFCGraph(nodes []cpnode.OpenFlareNode, now time.Time) []protocol.OFCGraphEdge {
	members := collectObservedOFCMembers(nodes, now, true)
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

func collectObservedOFCMembers(nodes []cpnode.OpenFlareNode, now time.Time, requireEdgeRole bool) map[string]ofcGraphMember {
	members := make(map[string]ofcGraphMember, len(nodes))
	for _, node := range nodes {
		if requireEdgeRole && (node.NodeType != nodeTypeEdge || node.OwnerUserID == 0 || node.IsQuarantined()) {
			continue
		}
		if node.OFCPeerLinksAt == nil || !node.OFCPeerLinksAt.After(now.Add(-ofcPeerLifetime)) {
			continue
		}
		var samples []protocol.OFCLinkObservation
		if json.Unmarshal([]byte(node.OFCPeerLinksJSON), &samples) != nil || len(samples) > maxOFCReports {
			continue
		}
		member := ofcGraphMember{node: node, links: make(map[string]protocol.OFCLinkObservation, len(samples))}
		for _, sample := range samples {
			if validOFCLinkObservation(node.NodeID, sample) {
				member.links[sample.NodeID] = sample
			}
		}
		members[node.NodeID] = member
	}
	return members
}
