// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

func adaptiveOFCGraph(ctx context.Context, node *model.OpenFlareNode, window []model.OpenFlareNode, baseline []protocol.OFCGraphEdge, since time.Time, twoHop bool) ([]protocol.OFCGraphEdge, error) {
	scope := node.OFCScope()
	swaps, err := loadOFCSwaps(ctx, scope)
	if err != nil {
		return nil, err
	}
	swaps = slices.DeleteFunc(slices.Clone(swaps), func(swap ofcSwap) bool { return !swap.Ready })
	if len(swaps) == 0 {
		return baseline, nil
	}

	retired := ofcRetiredPairs(swaps)
	baseline = slices.DeleteFunc(baseline, func(edge protocol.OFCGraphEdge) bool {
		return retired[ofcPair{edge.A, edge.B}]
	})
	relevant := ofcNearbySwaps(node.NodeID, baseline, swaps)
	members, err := loadOFCGraphMembers(ctx, scope, window, relevant, since)
	if err != nil {
		return nil, err
	}
	edges := make(map[ofcPair]protocol.OFCGraphEdge)
	addOFCGraphEdges(edges, members, retired, baseline)
	remote := ""
	for _, swap := range relevant {
		pair := swap.Link
		if edge, ok := confirmedOFCAdaptiveEdge(swap, members, since, twoHop); ok {
			edges[pair] = edge
			if peer := pair.other(node.NodeID); peer != "" {
				remote = peer
			}
		}
	}
	if remote != "" && twoHop {
		remoteNode := members[remote]
		remoteWindow, err := repository.ListOpenFlareOFCGraphNeighbors(ctx, &remoteNode, since)
		if err != nil {
			return nil, err
		}
		for _, peer := range remoteWindow {
			members[peer.NodeID] = peer
		}
		hops := confirmedOFCEdges(sortedOFCGraphWindow(remoteWindow, &remoteNode), since, true)
		addOFCGraphEdges(edges, members, retired, hops)
	}
	return ofcGraphNeighborhood(node.NodeID, edges), nil
}

func ofcRetiredPairs(swaps []ofcSwap) map[ofcPair]bool {
	retired := make(map[ofcPair]bool)
	for _, swap := range swaps {
		for _, edge := range swap.Retire {
			retired[edge.ofcPair] = true
		}
	}
	return retired
}

func ofcNearbySwaps(root string, baseline []protocol.OFCGraphEdge, swaps []ofcSwap) []ofcSwap {
	adjacent := map[string]bool{root: true}
	for _, edge := range baseline {
		if peer := (ofcPair{edge.A, edge.B}).other(root); peer != "" {
			adjacent[peer] = true
		}
	}
	return slices.DeleteFunc(swaps, func(swap ofcSwap) bool {
		return !adjacent[swap.Link.A] && !adjacent[swap.Link.B]
	})
}

func loadOFCGraphMembers(ctx context.Context, scope model.OFCScope, window []model.OpenFlareNode, swaps []ofcSwap, since time.Time) (map[string]model.OpenFlareNode, error) {
	members := make(map[string]model.OpenFlareNode)
	for _, member := range window {
		members[member.NodeID] = member
	}
	var outside []string
	for _, swap := range swaps {
		for _, id := range swap.participants() {
			if _, ok := members[id]; !ok {
				outside = append(outside, id)
			}
		}
	}
	if len(outside) == 0 {
		return members, nil
	}
	remote, err := repository.ListOpenFlareOFCTopologyParticipants(ctx, scope, since, outside)
	if err != nil {
		return nil, err
	}
	for _, member := range remote {
		members[member.NodeID] = member
	}
	return members, nil
}

func addOFCGraphEdges(target map[ofcPair]protocol.OFCGraphEdge, members map[string]model.OpenFlareNode, retired map[ofcPair]bool, edges []protocol.OFCGraphEdge) {
	for _, edge := range edges {
		pair := ofcPair{edge.A, edge.B}
		if !retired[pair] {
			edge.TopologyGraph = pairSupportsOFC(members[edge.A], members[edge.B], ofcTopologyGraphCapability)
			target[pair] = edge
		}
	}
}

func confirmedOFCAdaptiveEdge(swap ofcSwap, members map[string]model.OpenFlareNode, since time.Time, twoHop bool) (protocol.OFCGraphEdge, bool) {
	for _, id := range swap.participants() {
		if member, ok := members[id]; !ok || !isPublicNodeIP(member.IP) || !member.HasCapability(ofcTopologyCapability) {
			return protocol.OFCGraphEdge{}, false
		}
	}
	a, b := members[swap.Link.A], members[swap.Link.B]
	if !pairSupportsOFC(a, b, ofcTopologyGraphCapability) {
		return protocol.OFCGraphEdge{}, false
	}
	edge, confirmed := confirmedOFCGraphEdge(newOFCGraphMember(a, since), newOFCGraphMember(b, since), twoHop)
	edge.Adaptive, edge.TopologyGraph = true, true
	return edge, confirmed
}

func pairSupportsOFC(a, b model.OpenFlareNode, capability string) bool {
	return a.HasCapability(capability) && b.HasCapability(capability)
}

func ofcGraphNeighborhood(root string, edges map[ofcPair]protocol.OFCGraphEdge) []protocol.OFCGraphEdge {
	adjacent := map[string]bool{root: true}
	for pair := range edges {
		if peer := pair.other(root); peer != "" {
			adjacent[peer] = true
		}
	}
	result := slices.AppendSeq(make([]protocol.OFCGraphEdge, 0, len(edges)), maps.Values(edges))
	result = slices.DeleteFunc(result, func(edge protocol.OFCGraphEdge) bool {
		return !adjacent[edge.A] && !adjacent[edge.B]
	})
	slices.SortFunc(result, func(a, b protocol.OFCGraphEdge) int {
		// Preserve the direct edges if overlapping snapshots momentarily show extra paths.
		if directA, directB := (ofcPair{a.A, a.B}).other(root) != "", (ofcPair{b.A, b.B}).other(root) != ""; directA != directB {
			if directA {
				return -1
			}
			return 1
		}
		return compareOFCGraphEdges(a, b)
	})
	return result[:min(len(result), maxOFCLinks*maxOFCLinks)]
}

func compareOFCGraphEdges(a, b protocol.OFCGraphEdge) int {
	if a.A == b.A {
		return strings.Compare(a.B, b.B)
	}
	return strings.Compare(a.A, b.A)
}
