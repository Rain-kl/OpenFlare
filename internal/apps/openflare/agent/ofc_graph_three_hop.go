// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

const ofcThreeHopLimit = 3

func describeOFCThreeHopGraph(ctx context.Context, node *model.OpenFlareNode, since time.Time) (map[string]configResource, error) {
	edges, err := ofcGroupGraph(ctx, node, since, ofcThreeHopLimit)
	if err != nil {
		return nil, err
	}
	resource, err := inlineResource(ofcThreeHopNeighborhood(node.NodeID, edges), ofcThreeHopRevision)
	return map[string]configResource{ofcGraphKey: resource}, err
}

func ofcGroupGraph(ctx context.Context, node *model.OpenFlareNode, since time.Time, radius int) (map[ofcPair]protocol.OFCGraphEdge, error) {
	// Each authorized same-group edge spans at most one probe radius in ID order.
	window, err := repository.ListOpenFlareOFCThreeHopWindow(ctx, node, since, radius*ofcProbeRadius)
	if err != nil {
		return nil, err
	}
	window = sortedOFCGraphWindow(window, node)
	var swaps []ofcSwap
	if adaptiveOFC(ctx, node) {
		swaps, err = loadOFCSwaps(ctx, node.NetworkGroup)
		if err != nil {
			return nil, err
		}
		swaps = slices.DeleteFunc(slices.Clone(swaps), func(swap ofcSwap) bool { return !swap.Ready })
	}
	members := make(map[string]model.OpenFlareNode, len(window))
	for _, member := range window {
		members[member.NodeID] = member
	}
	baseline := confirmedOFCEdges(window, since, true)
	edges := make(map[ofcPair]protocol.OFCGraphEdge, len(baseline))
	addOFCGraphEdges(edges, members, ofcRetiredPairs(swaps), baseline)
	for _, swap := range swaps {
		if edge, ok := confirmedOFCAdaptiveEdge(swap, members, since, true); ok {
			edges[swap.Link] = edge
		}
	}
	// Simultaneous membership changes can briefly report edges from different
	// windows. Admit only a mutually bounded graph for the larger route scope.
	degree := make(map[string]int)
	for pair := range edges {
		degree[pair.A]++
		degree[pair.B]++
	}
	for pair, edge := range edges {
		if degree[pair.A] > maxOFCLinks || degree[pair.B] > maxOFCLinks {
			delete(edges, pair)
			continue
		}
		edge.ThreeHop = pairSupportsOFC(members[pair.A], members[pair.B], ofcThreeHopRevision)
		edge.BackboneRoute = edge.ThreeHop && pairSupportsOFC(members[pair.A], members[pair.B], ofcBackboneCapability)
		edges[pair] = edge
	}
	return edges, nil
}

func ofcThreeHopNeighborhood(root string, graph map[ofcPair]protocol.OFCGraphEdge) []protocol.OFCGraphEdge {
	// Include all incident edges up to the third hop so every path recipient can
	// validate the complete signed path, including the origin's certificate.
	distance := map[string]int{root: 0}
	for hop := range ofcThreeHopLimit {
		for pair := range graph {
			left, hasLeft := distance[pair.A]
			right, hasRight := distance[pair.B]
			if hasLeft && left == hop && !hasRight {
				distance[pair.B] = hop + 1
			}
			if hasRight && right == hop && !hasLeft {
				distance[pair.A] = hop + 1
			}
		}
	}
	result := make([]protocol.OFCGraphEdge, 0, len(graph))
	for pair, edge := range graph {
		left, hasLeft := distance[pair.A]
		right, hasRight := distance[pair.B]
		if (hasLeft && left < ofcThreeHopLimit) || (hasRight && right < ofcThreeHopLimit) {
			result = append(result, edge)
		}
	}
	slices.SortFunc(result, compareOFCGraphEdges)
	return result
}
