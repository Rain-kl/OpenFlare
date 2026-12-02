// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

const (
	ofcBackboneKey        = "ofc-backbone.v1"
	ofcBackboneCapability = ofcBackboneKey
	ofcBackboneRevision   = "backbone.v1"
)

func configuredOFCBackbones(ctx context.Context, node *model.OpenFlareNode) []model.OFCLink {
	if node.OwnerUserID != 0 || !node.HasCapability(ofcBackboneCapability) || !node.HasCapability(ofcThreeHopRevision) {
		return nil
	}
	var selected []model.OFCLink
	for _, link := range ofcPolicy(ctx).BackboneLinks {
		if link.Right.NetworkGroup == node.NetworkGroup {
			link.Left, link.Right = link.Right, link.Left
		}
		if link.Left.NetworkGroup == node.NetworkGroup {
			selected = append(selected, link)
		}
	}
	return selected
}

func describeOFCBackbone(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	links := configuredOFCBackbones(ctx, node)
	for _, link := range links {
		if link.Left.NodeID != node.NodeID {
			continue
		}
		members, err := loadOFCBackboneEndpoints(ctx, time.Now().Add(-ofcPeerLifetime), []model.OFCLink{link})
		if err != nil {
			return nil, err
		}
		_, local := members[link.Left]
		if peer, ok := members[link.Right]; local && ok {
			resource, err := inlineResource(ofcNeighbor(peer), "")
			return map[string]configResource{ofcBackboneKey: resource}, err
		}
	}
	return nil, nil
}

func loadOFCBackboneEndpoints(ctx context.Context, since time.Time, links []model.OFCLink) (map[model.OFCEndpoint]model.OpenFlareNode, error) {
	var ids []string
	for _, link := range links {
		ids = append(ids, link.Left.NodeID, link.Right.NodeID)
	}
	members, err := repository.ListOpenFlareOFCBackboneEndpoints(ctx, since, ids)
	if err != nil {
		return nil, err
	}
	endpoints := make(map[model.OFCEndpoint]model.OpenFlareNode, len(members))
	for _, member := range members {
		if ofcEligible(&member) && member.HasCapability(ofcBackboneCapability) && member.HasCapability(ofcThreeHopRevision) {
			endpoints[model.OFCEndpoint{NodeID: member.NodeID, NetworkGroup: member.NetworkGroup}] = member
		}
	}
	return endpoints, nil
}

func describeOFCBackboneGraph(ctx context.Context, node *model.OpenFlareNode, since time.Time, links []model.OFCLink) (map[string]configResource, error) {
	edges, err := ofcGroupGraph(ctx, node, since, ofcThreeHopLimit)
	if err != nil {
		return nil, err
	}
	endpoints, err := loadOFCBackboneEndpoints(ctx, since, links)
	if err != nil {
		return nil, err
	}
	advanced := false
	var remotes []model.OpenFlareNode
	for _, link := range links {
		local, here := endpoints[link.Left]
		remote, there := endpoints[link.Right]
		if !here || !there || !ofcWithinTwoHops(edges, node.NodeID, local.NodeID) {
			continue
		}
		edge, ok := confirmOFCBackbone(local, remote, since)
		if !ok {
			continue
		}
		edges[ofcPair{edge.A, edge.B}] = edge
		advanced = true
		remotes = append(remotes, remote)
		remoteEdges, err := ofcGroupGraph(ctx, &remote, since, ofcThreeHopLimit-1)
		if err != nil {
			return nil, err
		}
		maps.Copy(edges, remoteEdges)
	}
	if !advanced {
		return nil, nil
	}
	neighborhood := ofcThreeHopNeighborhood(node.NodeID, edges)
	sources := ofcBackboneSources(ofcPolicy(ctx), neighborhood, remotes)
	resource, err := inlineResource(protocol.OFCBackboneGraph{Edges: neighborhood, Sources: sources}, ofcBackboneRevision)
	return map[string]configResource{ofcGraphKey: resource}, err
}

func ofcBackboneSources(policy model.OFCPolicy, neighborhood []protocol.OFCGraphEdge, remotes []model.OpenFlareNode) []string {
	reachable := make(map[string]bool, len(neighborhood))
	for _, edge := range neighborhood {
		reachable[edge.A], reachable[edge.B] = true, true
	}
	sources := make([]string, 0, len(remotes))
	for _, remote := range remotes {
		before := len(sources)
		for _, id := range policy.FillOwners(remote.NetworkGroup) {
			if reachable[id] {
				sources = append(sources, id)
			}
		}
		if len(sources) == before && reachable[remote.NodeID] {
			sources = append(sources, remote.NodeID)
		}
	}
	slices.Sort(sources)
	return slices.Compact(sources)
}

func ofcWithinTwoHops(edges map[ofcPair]protocol.OFCGraphEdge, start, target string) bool {
	if start == target {
		return true
	}
	for edge := range edges {
		if hop := edge.other(start); hop != "" {
			if hop == target {
				return true
			}
			for next := range edges {
				if next.other(hop) == target {
					return true
				}
			}
		}
	}
	return false
}

func confirmOFCBackbone(a, b model.OpenFlareNode, since time.Time) (protocol.OFCGraphEdge, bool) {
	if a.NodeID > b.NodeID {
		a, b = b, a
	}
	left, right := ofcBackboneObservation(a, b.NodeID, since), ofcBackboneObservation(b, a.NodeID, since)
	edge, ok := confirmedOFCGraphEdge(left, right, true)
	edge.ThreeHop, edge.BackboneRoute = ok, ok
	edge.TopologyGraph = pairSupportsOFC(a, b, ofcTopologyGraphCapability)
	return edge, ok
}

func ofcBackboneObservation(node model.OpenFlareNode, peer string, since time.Time) ofcGraphMember {
	member := ofcGraphMember{node: node}
	if node.OFCPeerLinksAt == nil || node.OFCPeerLinksAt.Before(since) {
		return member
	}
	var links []protocol.OFCLinkObservation
	if json.Unmarshal([]byte(node.OFCPeerLinksJSON), &links) != nil || len(links) > maxOFCReports {
		return member
	}
	for _, link := range links {
		if link.NodeID == peer && link.Backbone && !link.Probe && !link.Staging && validOFCLinkObservation(node.NodeID, link) {
			member.links = map[string]protocol.OFCLinkObservation{peer: link}
			break
		}
	}
	return member
}
