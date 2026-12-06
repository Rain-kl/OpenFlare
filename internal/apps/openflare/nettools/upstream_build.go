// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nettools

import (
	"sort"

	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
)

func buildLayeredUpstreamGraph(
	originASN uint32,
	dataSource string,
	rawEdges map[edgePair]int,
	observedLookup map[edgePair]observedEdgeStats,
) ([]ASUpstreamNode, []ASUpstreamEdge) {
	kept := pruneUpstreamEdges(originASN, rawEdges)
	if len(kept) == 0 {
		node := enrichUpstreamNode(originASN, upstreamRoleOrigin, 0, 1)
		return []ASUpstreamNode{node}, []ASUpstreamEdge{}
	}

	bfsDist := computeBFSFromOrigin(originASN, kept)
	hasSecondTier1, maxTransit := classifyGraphRanges(originASN, kept, bfsDist)
	layerByASN, roleByASN := assignLayersAndRoles(originASN, kept, bfsDist, hasSecondTier1, maxTransit)

	forwardEdges := filterForwardEdges(kept, layerByASN)
	activeNodes := collectConnectedNodes(originASN, forwardEdges)
	if len(forwardEdges) == 0 {
		node := enrichUpstreamNode(originASN, upstreamRoleOrigin, 0, 1)
		return []ASUpstreamNode{node}, []ASUpstreamEdge{}
	}

	nodeHits := computeNodePathHits(originASN, forwardEdges)
	nodes := make([]ASUpstreamNode, 0, len(activeNodes))
	for asn := range activeNodes {
		nodes = append(nodes, enrichUpstreamNode(asn, roleByASN[asn], layerByASN[asn], nodeHits[asn]))
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Layer != nodes[j].Layer {
			return nodes[i].Layer < nodes[j].Layer
		}
		if nodes[i].PathHits != nodes[j].PathHits {
			return nodes[i].PathHits > nodes[j].PathHits
		}
		return nodes[i].ASN < nodes[j].ASN
	})

	finalEdges := buildResponseEdges(forwardEdges, dataSource, observedLookup)
	return nodes, finalEdges
}

type scoredEdge struct {
	pair edgePair
	hits int
}

func buildSortedAdjacency(rawEdges map[edgePair]int) map[uint32][]scoredEdge {
	adj := make(map[uint32][]scoredEdge)
	for pair, hits := range rawEdges {
		if pair.from == 0 || pair.to == 0 || pair.from == pair.to || hits <= 0 {
			continue
		}
		adj[pair.from] = append(adj[pair.from], scoredEdge{pair: pair, hits: hits})
	}
	for from, list := range adj {
		sort.Slice(list, func(i, j int) bool {
			if list[i].hits != list[j].hits {
				return list[i].hits > list[j].hits
			}
			return list[i].pair.to < list[j].pair.to
		})
		adj[from] = list
	}
	return adj
}

func pruneUpstreamEdges(originASN uint32, rawEdges map[edgePair]int) map[edgePair]int {
	adj := buildSortedAdjacency(rawEdges)
	kept := make(map[edgePair]int)
	directList := adj[originASN]
	if len(directList) > maxDirectUpstreams {
		directList = directList[:maxDirectUpstreams]
	}
	for _, se := range directList {
		kept[se.pair] = se.hits
	}

	tier1Targets := make(map[uint32]bool)
	retainTier1InterconnectEdges(originASN, directList, adj, kept, tier1Targets)
	retainTransitUpstreamEdges(originASN, directList, adj, kept, tier1Targets)
	return kept
}

func retainTier1InterconnectEdges(
	originASN uint32,
	directList []scoredEdge,
	adj map[uint32][]scoredEdge,
	kept map[edgePair]int,
	tier1Targets map[uint32]bool,
) {
	for _, se := range directList {
		if !pkgnetintel.IsTier1ASN(se.pair.to) {
			continue
		}
		for _, nxt := range adj[se.pair.to] {
			if !pkgnetintel.IsTier1ASN(nxt.pair.to) || nxt.pair.to == originASN || nxt.pair.to == se.pair.to {
				continue
			}
			if !tier1Targets[nxt.pair.to] && len(tier1Targets) >= maxTier1Targets {
				continue
			}
			tier1Targets[nxt.pair.to] = true
			kept[nxt.pair] = nxt.hits
		}
	}
}

func retainTransitUpstreamEdges(
	originASN uint32,
	directList []scoredEdge,
	adj map[uint32][]scoredEdge,
	kept map[edgePair]int,
	tier1Targets map[uint32]bool,
) {
	transitSet := make(map[uint32]bool)
	for _, se := range directList {
		if pkgnetintel.IsTier1ASN(se.pair.to) {
			continue
		}
		for _, nxt := range adj[se.pair.to] {
			if nxt.pair.to == originASN || nxt.pair.to == se.pair.to {
				continue
			}
			if pkgnetintel.IsTier1ASN(nxt.pair.to) {
				if tier1Targets[nxt.pair.to] || len(tier1Targets) < maxTier1Targets {
					tier1Targets[nxt.pair.to] = true
					kept[nxt.pair] = nxt.hits
				}
				continue
			}
			if !transitSet[nxt.pair.to] && len(transitSet) >= maxTransitNodes {
				continue
			}
			transitSet[nxt.pair.to] = true
			kept[nxt.pair] = nxt.hits
			retainThirdHopTier1Edges(nxt.pair.to, adj, kept, tier1Targets)
		}
	}
}

func retainThirdHopTier1Edges(
	transitASN uint32,
	adj map[uint32][]scoredEdge,
	kept map[edgePair]int,
	tier1Targets map[uint32]bool,
) {
	for _, hop3 := range adj[transitASN] {
		if !pkgnetintel.IsTier1ASN(hop3.pair.to) {
			continue
		}
		if !tier1Targets[hop3.pair.to] && len(tier1Targets) >= maxTier1Targets {
			continue
		}
		tier1Targets[hop3.pair.to] = true
		kept[hop3.pair] = hop3.hits
	}
}

func computeBFSFromOrigin(originASN uint32, kept map[edgePair]int) map[uint32]int {
	adj := make(map[uint32][]uint32)
	for pair := range kept {
		adj[pair.from] = append(adj[pair.from], pair.to)
	}
	dist := map[uint32]int{originASN: 0}
	queue := []uint32{originASN}
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		for _, nxt := range adj[cur] {
			if _, ok := dist[nxt]; ok {
				continue
			}
			dist[nxt] = dist[cur] + 1
			queue = append(queue, nxt)
		}
	}
	return dist
}

func classifyGraphRanges(originASN uint32, kept map[edgePair]int, bfsDist map[uint32]int) (bool, int) {
	maxTransit := 0
	for asn, d := range bfsDist {
		if asn == originASN || pkgnetintel.IsTier1ASN(asn) {
			continue
		}
		layer := min(max(1, d), maxTransitLayer)
		if layer > maxTransit {
			maxTransit = layer
		}
	}

	directTier1 := make(map[uint32]bool)
	for pair := range kept {
		if pair.from == originASN && pkgnetintel.IsTier1ASN(pair.to) {
			directTier1[pair.to] = true
		}
	}
	hasTier1Upstream := false
	for pair := range kept {
		if directTier1[pair.from] && pkgnetintel.IsTier1ASN(pair.to) && pair.to != pair.from {
			hasTier1Upstream = true
			break
		}
	}
	return hasTier1Upstream, maxTransit
}

func assignLayersAndRoles(
	originASN uint32,
	kept map[edgePair]int,
	bfsDist map[uint32]int,
	hasTier1Upstream bool,
	maxTransit int,
) (map[uint32]int, map[uint32]string) {
	directTier1 := make(map[uint32]bool)
	hasOutgoingToTier1 := make(map[uint32]bool)
	for pair := range kept {
		if pair.from == originASN && pkgnetintel.IsTier1ASN(pair.to) {
			directTier1[pair.to] = true
		}
		if pkgnetintel.IsTier1ASN(pair.from) && pkgnetintel.IsTier1ASN(pair.to) && pair.to != pair.from {
			hasOutgoingToTier1[pair.from] = true
		}
	}

	layers := make(map[uint32]int, len(bfsDist))
	roles := make(map[uint32]string, len(bfsDist))
	layers[originASN] = 0
	roles[originASN] = upstreamRoleOrigin

	for asn, d := range bfsDist {
		if asn == originASN {
			continue
		}
		if !pkgnetintel.IsTier1ASN(asn) {
			layers[asn] = min(max(1, d), maxTransitLayer)
			roles[asn] = upstreamRoleTransit
			continue
		}
		if directTier1[asn] && hasOutgoingToTier1[asn] {
			layers[asn] = maxTransit + 1
			roles[asn] = upstreamRoleTier1Upstream
			continue
		}
		if hasTier1Upstream {
			layers[asn] = maxTransit + maxTransitLayer
		} else {
			layers[asn] = maxTransit + 1
		}
		roles[asn] = upstreamRoleTier1
	}
	return layers, roles
}

func filterForwardEdges(kept map[edgePair]int, layers map[uint32]int) map[edgePair]int {
	forward := make(map[edgePair]int, len(kept))
	for pair, hits := range kept {
		lFrom, okFrom := layers[pair.from]
		lTo, okTo := layers[pair.to]
		if !okFrom || !okTo || lFrom >= lTo {
			continue
		}
		forward[pair] = hits
	}
	return forward
}

func collectConnectedNodes(originASN uint32, forward map[edgePair]int) map[uint32]bool {
	nodes := map[uint32]bool{originASN: true}
	for pair := range forward {
		nodes[pair.from] = true
		nodes[pair.to] = true
	}
	return nodes
}

func computeNodePathHits(originASN uint32, forward map[edgePair]int) map[uint32]int {
	hits := make(map[uint32]int)
	for pair, h := range forward {
		if pair.from == originASN {
			hits[originASN] += h
		}
		hits[pair.to] += h
	}
	return hits
}

func enrichUpstreamNode(asn uint32, role string, layer, pathHits int) ASUpstreamNode {
	info := netintel.LookupASN(asn)
	fullName := ""
	country := ""
	class := ""
	var tags []string
	if info != nil {
		fullName = info.Name
		country = info.Country
		class = info.Class
		if len(info.Tags) > 0 {
			tags = append([]string(nil), info.Tags...)
		}
	}
	shortName := pkgnetintel.ShortASNLabel(asn, fullName)
	if fullName == "" {
		fullName = shortName
	}
	return ASUpstreamNode{
		ASN:       asn,
		Name:      fullName,
		ShortName: shortName,
		Country:   country,
		Class:     class,
		Tags:      tags,
		Role:      role,
		Layer:     layer,
		IsTier1:   pkgnetintel.IsTier1ASN(asn),
		PathHits:  pathHits,
	}
}

func buildResponseEdges(
	forward map[edgePair]int,
	dataSource string,
	observedLookup map[edgePair]observedEdgeStats,
) []ASUpstreamEdge {
	out := make([]ASUpstreamEdge, 0, len(forward))
	for pair, hits := range forward {
		kind := edgeKindUpstream
		if dataSource == upstreamSourceObserved {
			kind = edgeKindObserved
		} else if pkgnetintel.IsTier1ASN(pair.from) && pkgnetintel.IsTier1ASN(pair.to) {
			kind = edgeKindTier1Interconnect
		}
		obs := observedLookup[pair]
		out = append(out, ASUpstreamEdge{
			From:          pair.from,
			To:            pair.to,
			Kind:          kind,
			PathHits:      hits,
			ObservedRTTMs: obs.avgRTTMs,
			SampleCount:   obs.sampleCount,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PathHits != out[j].PathHits {
			return out[i].PathHits > out[j].PathHits
		}
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out
}

func cloneNeighborItems(items []ASNeighborItem) []ASNeighborItem {
	out := make([]ASNeighborItem, len(items))
	for i := range items {
		out[i] = items[i]
		if len(items[i].Tags) > 0 {
			out[i].Tags = append([]string(nil), items[i].Tags...)
		}
	}
	return out
}

func sliceNeighborItems(items []ASNeighborItem, limit int) []ASNeighborItem {
	if len(items) == 0 {
		return nil
	}
	n := len(items)
	if limit > 0 && limit < n {
		n = limit
	}
	return cloneNeighborItems(items[:n])
}
