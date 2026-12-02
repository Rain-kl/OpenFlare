// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

const (
	ofcMaxSwaps       = 64
	ofcSwapTimeout    = 40 * time.Second
	ofcMinImprovement = 2_000 // microseconds
	ofcMaxShortcutRTT = 35_000
	ofcMaxRetirements = 2
	ofcMinimumExits   = 2
)

type ofcPair struct {
	A string
	B string
}

func (pair ofcPair) other(node string) string {
	switch node {
	case pair.A:
		return pair.B
	case pair.B:
		return pair.A
	default:
		return ""
	}
}

type ofcRetiredLink struct {
	ofcPair
	Session string
}

type ofcSwap struct {
	Link    ofcPair
	Retire  []ofcRetiredLink
	Ready   bool
	Expires time.Time
}

func (swap ofcSwap) participants() []string {
	nodes := []string{swap.Link.A, swap.Link.B}
	for _, retired := range swap.Retire {
		if retired.A != swap.Link.A && retired.A != swap.Link.B {
			nodes = append(nodes, retired.A)
		}
		if retired.B != swap.Link.A && retired.B != swap.Link.B {
			nodes = append(nodes, retired.B)
		}
	}
	return nodes
}

type ofcTopologySnapshot struct {
	members  []model.OpenFlareNode
	order    map[string]int
	reports  map[string]map[string]protocol.OFCLinkObservation
	baseline map[string][]ofcPair
}

func newOFCTopologySnapshot(members []model.OpenFlareNode, since time.Time) ofcTopologySnapshot {
	snapshot := ofcTopologySnapshot{
		members:  members,
		order:    make(map[string]int, len(members)),
		reports:  make(map[string]map[string]protocol.OFCLinkObservation, len(members)),
		baseline: make(map[string][]ofcPair, len(members)),
	}
	for i, node := range members {
		if !isPublicNodeIP(node.IP) {
			continue
		}
		snapshot.order[node.NodeID] = i
		if node.OFCPeerLinksAt != nil && !node.OFCPeerLinksAt.Before(since) {
			var samples []protocol.OFCLinkObservation
			if json.Unmarshal([]byte(node.OFCPeerLinksJSON), &samples) == nil && len(samples) <= maxOFCReports {
				snapshot.reports[node.NodeID] = make(map[string]protocol.OFCLinkObservation, len(samples))
				for _, sample := range samples {
					if !sample.Backbone {
						snapshot.reports[node.NodeID][sample.NodeID] = sample
					}
				}
			}
		}
		for j := i + 1; j < min(len(members), i+1+repository.OFCNeighborsPerSide); j++ {
			peer := members[j]
			if isPublicNodeIP(peer.IP) {
				pair := ofcPair{node.NodeID, peer.NodeID}
				snapshot.baseline[pair.A] = append(snapshot.baseline[pair.A], pair)
				snapshot.baseline[pair.B] = append(snapshot.baseline[pair.B], pair)
			}
		}
	}
	return snapshot
}

func (snapshot ofcTopologySnapshot) supports(id string) bool {
	index, ok := snapshot.order[id]
	return ok && snapshot.members[index].HasCapability(ofcTopologyCapability)
}

func (snapshot ofcTopologySnapshot) confirmed(pair ofcPair, probe bool, staging bool) (protocol.OFCLinkObservation, bool) {
	a, foundA := snapshot.reports[pair.A][pair.B]
	b, foundB := snapshot.reports[pair.B][pair.A]
	if !foundA || !foundB || a.ConnectionID != b.ConnectionID || a.Probe != probe || b.Probe != probe ||
		a.Staging != staging || b.Staging != staging {
		return protocol.OFCLinkObservation{}, false
	}
	a.RTTMicros = max(a.RTTMicros, b.RTTMicros)
	return a, true
}

func (snapshot ofcTopologySnapshot) hasProtectedPath(pair ofcPair) bool {
	a, b := snapshot.order[pair.A], snapshot.order[pair.B]
	if !snapshot.supports(pair.A) || !snapshot.supports(pair.B) || b-a != repository.OFCNeighborsPerSide {
		return false
	}
	middle := snapshot.members[a+1].NodeID
	asnA, asnB := snapshot.members[a].ASN, snapshot.members[b].ASN
	if asnA != 0 && asnB != 0 && asnA != asnB {
		return false
	}
	if _, ok := snapshot.order[middle]; !ok {
		return false
	}
	_, first := snapshot.confirmed(ofcPair{pair.A, middle}, false, false)
	_, last := snapshot.confirmed(ofcPair{middle, pair.B}, false, false)
	return first && last && snapshot.hasOtherExits(pair.A, pair) && snapshot.hasOtherExits(pair.B, pair)
}

func (snapshot ofcTopologySnapshot) hasOtherExits(node string, retired ofcPair) bool {
	confirmed := 0
	for _, alternative := range snapshot.baseline[node] {
		if alternative != retired {
			if _, live := snapshot.confirmed(alternative, false, false); live {
				confirmed++
			}
		}
	}
	return confirmed >= ofcMinimumExits
}

func ofcImprovesRTT(candidate, current uint64) bool {
	const minimumGainDivisor = 4
	return candidate+ofcMinImprovement <= current && candidate <= current-current/minimumGainDivisor
}

func (snapshot ofcTopologySnapshot) removals(pair ofcPair, newRTT uint64, reserved map[string]bool) ([]ofcRetiredLink, bool) {
	retire := make([]ofcRetiredLink, 0, ofcMaxRetirements)
	for _, node := range []string{pair.A, pair.B} {
		if len(snapshot.baseline[node]) < maxOFCLinks {
			continue
		}
		var slowest uint64
		var old ofcRetiredLink
		for _, edge := range snapshot.baseline[node] {
			peer := edge.other(node)
			if reserved[peer] || peer == pair.other(node) || (len(retire) > 0 && retire[0].other(pair.A) == peer) {
				continue
			}
			link, ok := snapshot.confirmed(edge, false, false)
			if ok && link.RTTMicros > slowest && ofcImprovesRTT(newRTT, link.RTTMicros) && snapshot.hasProtectedPath(edge) {
				old, slowest = ofcRetiredLink{ofcPair: edge, Session: link.ConnectionID}, link.RTTMicros
			}
		}
		if slowest == 0 {
			return nil, false
		}
		retire = append(retire, old)
	}
	return retire, true
}

func (snapshot ofcTopologySnapshot) nextSwap(reserved map[string]bool, now time.Time) (ofcSwap, bool) {
	var best ofcSwap
	var bestRTT uint64 = ofcMaxShortcutRTT
	for _, node := range snapshot.members {
		a := node.NodeID
		if reserved[a] || !snapshot.supports(a) {
			continue
		}
		for b, sample := range snapshot.reports[a] {
			if !sample.Probe || a >= b || reserved[b] || !snapshot.supports(b) {
				continue
			}
			pair := ofcPair{a, b}
			distance := snapshot.order[b] - snapshot.order[a]
			if distance <= repository.OFCNeighborsPerSide || distance > ofcProbeRadius {
				continue
			}
			link, ok := snapshot.confirmed(pair, true, false)
			if !ok || link.RTTMicros >= bestRTT {
				continue
			}
			retire, ok := snapshot.removals(pair, link.RTTMicros, reserved)
			if ok {
				best, bestRTT = ofcSwap{Link: pair, Retire: retire, Expires: now.Add(ofcSwapTimeout)}, link.RTTMicros
			}
		}
	}
	return best, best.Link.A != ""
}

func (snapshot ofcTopologySnapshot) advanceSwap(swap ofcSwap, now time.Time) (ofcSwap, bool) {
	for _, id := range swap.participants() {
		if !snapshot.supports(id) {
			return swap, false
		}
	}
	if !snapshot.fits(swap) {
		return swap, false
	}
	for _, old := range swap.Retire {
		if !snapshot.hasProtectedPath(old.ofcPair) {
			return swap, false
		}
	}
	if swap.Ready {
		link, live := snapshot.confirmed(swap.Link, false, false)
		return swap, now.Before(swap.Expires) || live && link.RTTMicros < ofcMaxShortcutRTT
	}
	if !now.Before(swap.Expires) {
		return swap, false
	}
	link, live := snapshot.confirmed(swap.Link, false, true)
	if !live {
		return swap, true
	}
	if link.RTTMicros >= ofcMaxShortcutRTT {
		return swap, false
	}
	for i, old := range swap.Retire {
		sample, live := snapshot.confirmed(old.ofcPair, false, false)
		if !live || !ofcImprovesRTT(link.RTTMicros, sample.RTTMicros) {
			return swap, false
		}
		swap.Retire[i].Session = sample.ConnectionID
	}
	swap.Ready, swap.Expires = true, now.Add(ofcPeerLifetime)
	return swap, true
}

func (snapshot ofcTopologySnapshot) fits(swap ofcSwap) bool {
	distance := snapshot.order[swap.Link.B] - snapshot.order[swap.Link.A]
	if distance <= repository.OFCNeighborsPerSide || distance > ofcProbeRadius {
		return false
	}
	for _, node := range []string{swap.Link.A, swap.Link.B} {
		baseline := snapshot.baseline[node]
		if slices.Contains(baseline, swap.Link) {
			return false
		}
		if len(baseline) >= maxOFCLinks && !slices.ContainsFunc(swap.Retire, func(old ofcRetiredLink) bool {
			return old.other(node) != "" && slices.Contains(baseline, old.ofcPair)
		}) {
			return false
		}
	}
	return true
}

func (snapshot ofcTopologySnapshot) update(swaps []ofcSwap, now time.Time) []ofcSwap {
	next := make([]ofcSwap, 0, len(swaps)+1)
	reserved := make(map[string]bool)
	pending := false
	for _, swap := range swaps {
		if current, keep := snapshot.advanceSwap(swap, now); keep {
			next = append(next, current)
			for _, id := range current.participants() {
				reserved[id] = true
			}
			pending = pending || !current.Ready
		}
	}
	if !pending && len(next) < ofcMaxSwaps {
		if swap, ok := snapshot.nextSwap(reserved, now); ok {
			next = append(next, swap)
		}
	}
	return next
}
