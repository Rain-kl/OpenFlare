// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/Rain-kl/Wavelet/internal/infra/config"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
)

const (
	ofcBackboneKey        = "ofc-backbone.v1"
	ofcBackboneCapability = ofcBackboneKey
	ofcBackboneRevision   = "backbone.v1"
	ofcMaxBackbones       = 128
	ofcBackbonesPerGroup  = 2
	ofcEndsPerBackbone    = 2
)

func configuredOFCBackbones(node *model.OpenFlareNode) ([]config.OFCBackboneLink, error) {
	if !node.HasCapability(ofcBackboneCapability) || !node.HasCapability(ofcThreeHopRevision) {
		return nil, nil
	}
	links := config.Config.OFCBackboneLinks
	if len(links) > ofcMaxBackbones {
		return nil, errors.New("too many OFC backbone pairs")
	}
	byNode := make(map[string]bool, len(links)*ofcEndsPerBackbone)
	byGroup := make(map[string]int)
	var selected []config.OFCBackboneLink
	for _, link := range links {
		if link.Left.NetworkGroup == link.Right.NetworkGroup {
			return nil, errors.New("OFC backbone pair must span different network groups")
		}
		for _, end := range []config.OFCBackboneEndpoint{link.Left, link.Right} {
			if end.NodeID == "" || len(end.NodeID) > 64 || end.NetworkGroup == "" || byNode[end.NodeID] {
				return nil, errors.New("invalid or duplicate OFC backbone endpoint")
			}
			byNode[end.NodeID] = true
			byGroup[end.NetworkGroup]++
			if byGroup[end.NetworkGroup] > ofcBackbonesPerGroup {
				return nil, errors.New("too many OFC backbone endpoints in one group")
			}
		}
		if link.Right.NetworkGroup == node.NetworkGroup {
			link.Left, link.Right = link.Right, link.Left
		}
		if link.Left.NetworkGroup == node.NetworkGroup {
			selected = append(selected, link)
		}
	}
	return selected, nil
}

func describeOFCBackbone(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	links, err := configuredOFCBackbones(node)
	if err != nil {
		return nil, err
	}
	for _, link := range links {
		if link.Left.NodeID != node.NodeID {
			continue
		}
		members, err := loadOFCBackboneEndpoints(ctx, time.Now().Add(-ofcPeerLifetime), []config.OFCBackboneLink{link})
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

func loadOFCBackboneEndpoints(ctx context.Context, since time.Time, links []config.OFCBackboneLink) (map[config.OFCBackboneEndpoint]model.OpenFlareNode, error) {
	var ids []string
	for _, link := range links {
		ids = append(ids, link.Left.NodeID, link.Right.NodeID)
	}
	members, err := repository.ListOpenFlareOFCBackboneEndpoints(ctx, since, ids)
	if err != nil {
		return nil, err
	}
	endpoints := make(map[config.OFCBackboneEndpoint]model.OpenFlareNode, len(members))
	for _, member := range members {
		if ofcEligible(&member) && member.HasCapability(ofcBackboneCapability) && member.HasCapability(ofcThreeHopRevision) {
			endpoints[config.OFCBackboneEndpoint{NodeID: member.NodeID, NetworkGroup: member.NetworkGroup}] = member
		}
	}
	return endpoints, nil
}

func describeOFCBackboneGraph(ctx context.Context, node *model.OpenFlareNode, since time.Time, links []config.OFCBackboneLink) (map[string]configResource, error) {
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
	sources := ofcBackboneSources(neighborhood, remotes)
	resource, err := inlineResource(protocol.OFCBackboneGraph{Edges: neighborhood, Sources: sources}, ofcBackboneRevision)
	return map[string]configResource{ofcGraphKey: resource}, err
}

func ofcBackboneSources(neighborhood []protocol.OFCGraphEdge, remotes []model.OpenFlareNode) []string {
	reachable := make(map[string]bool, len(neighborhood))
	for _, edge := range neighborhood {
		reachable[edge.A], reachable[edge.B] = true, true
	}
	sources := make([]string, 0, len(remotes))
	for _, remote := range remotes {
		before := len(sources)
		index := slices.IndexFunc(config.Config.OFCFillGroups, func(group config.OFCFillGroupConfig) bool {
			return group.NetworkGroup == remote.NetworkGroup
		})
		if index >= 0 && len(config.Config.OFCFillGroups[index].Owners) <= maxOFCFillOwners {
			for _, id := range config.Config.OFCFillGroups[index].Owners {
				if reachable[id] {
					sources = append(sources, id)
				}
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
