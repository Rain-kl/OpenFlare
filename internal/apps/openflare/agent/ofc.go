// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"hash/fnv"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"golang.org/x/sync/singleflight"
)

const (
	ofcNeighborsKey         = "ofc-neighbors.v1"
	ofcPeerLifetime         = 30 * time.Second
	maxOFCReports           = 32
	maxOFCRTTMicros         = 10 * 1_000_000
	fullMeshMaxNodes        = 25
	maxMeshPeers            = 24
	nearestPeerQuota        = 6
	ringSideQuota           = 6
	discoveryRotationPeriod = 2 * time.Minute
	lsdbCacheTTL            = 3 * time.Second
	maxMeshNodeFetch        = 512
	ofcLSDBVersionLen       = 16
)

type meshSnapshotEntry struct {
	expiresAt    time.Time
	topology     meshTopology
	lsdbResource configResource
}

var meshSnapshotCache = struct {
	mu      sync.Mutex
	entries map[uint64]meshSnapshotEntry
	group   singleflight.Group
}{
	entries: make(map[uint64]meshSnapshotEntry),
}

func ofcEligible(node *cpnode.OpenFlareNode) bool {
	return node != nil && node.NodeType == nodeTypeEdge && node.Engine == enginePingora &&
		node.OwnerUserID != 0 && isPublicNodeIP(node.IP) && !node.IsQuarantined()
}

func applyOFCPeer(ctx context.Context, node *cpnode.OpenFlareNode, report *protocol.OFCPeerAdvertisement) {
	node.OFCPeerPort, node.OFCPeerCertificate = 0, ""
	node.OFCPeerLinksJSON = ""
	node.OFCPeerLinksAt = nil
	if report == nil || report.Port == 0 || report.Port != node.OFCPeerListenPort || !ofcEligible(node) {
		return
	}
	if validateOFCCertificate(node.NodeID, report.Certificate, time.Now().UTC()) {
		node.OFCPeerPort, node.OFCPeerCertificate = report.Port, report.Certificate
		node.OFCPeerLinksJSON = encodeOFCLinkObservations(ctx, node.NodeID, report)
		if node.OFCPeerLinksJSON != "" {
			receivedAt := time.Now().UTC()
			node.OFCPeerLinksAt = &receivedAt
		}
	}
}

func encodeOFCLinkObservations(ctx context.Context, nodeID string, report *protocol.OFCPeerAdvertisement) string {
	links := report.Links
	if len(links) == 0 || len(links) > maxOFCReports {
		return ""
	}
	seen := make(map[string]struct{}, len(links))
	accepted := make([]protocol.OFCLinkObservation, 0, len(links))
	for _, link := range links {
		if !validOFCLinkObservation(nodeID, link) {
			continue
		}
		if _, duplicate := seen[link.NodeID]; duplicate {
			return ""
		}
		seen[link.NodeID] = struct{}{}
		accepted = append(accepted, link)
	}
	if len(accepted) == 0 {
		return ""
	}
	encoded, err := json.Marshal(accepted)
	if err != nil {
		logger.ErrorF(ctx, "encode mesh link observations for node %s: %v", nodeID, err)
		return ""
	}
	return string(encoded)
}

func validOFCLinkObservation(nodeID string, link protocol.OFCLinkObservation) bool {
	return link.NodeID != "" && link.NodeID != nodeID && len(link.NodeID) <= 64 &&
		link.RTTMicros > 0 && link.RTTMicros <= maxOFCRTTMicros &&
		link.LostPackets <= link.SentPackets
}

func validateOFCCertificate(nodeID, encoded string, now time.Time) bool {
	if len(encoded) == 0 || len(encoded) > 1024 {
		return false
	}
	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil || certificate.Subject.CommonName != nodeID || certificate.IsCA ||
		!certificate.BasicConstraintsValid || certificate.PublicKeyAlgorithm != x509.Ed25519 ||
		certificate.KeyUsage != x509.KeyUsageDigitalSignature ||
		now.Before(certificate.NotBefore) || !now.Before(certificate.NotAfter) {
		return false
	}
	return certificate.VerifyHostname("ofc.openflare.internal") == nil &&
		certificate.CheckSignature(certificate.SignatureAlgorithm, certificate.RawTBSCertificate, certificate.Signature) == nil
}

func getOrBuildMeshSnapshot(ctx context.Context, node *cpnode.OpenFlareNode) (meshSnapshotEntry, error) {
	now := time.Now().UTC()
	ownerID := node.OwnerUserID

	meshSnapshotCache.mu.Lock()
	for id, cached := range meshSnapshotCache.entries {
		if !now.Before(cached.expiresAt) {
			delete(meshSnapshotCache.entries, id)
		}
	}
	if cached, ok := meshSnapshotCache.entries[ownerID]; ok {
		meshSnapshotCache.mu.Unlock()
		return cached, nil
	}
	meshSnapshotCache.mu.Unlock()

	scope := node.OFCScope()
	result, err, _ := meshSnapshotCache.group.Do(strconv.FormatUint(ownerID, 10), func() (any, error) {
		buildNow := time.Now().UTC()
		// A caller can miss the cache just before an earlier singleflight
		// finishes. Recheck inside the flight before querying the database.
		meshSnapshotCache.mu.Lock()
		cached, ok := meshSnapshotCache.entries[ownerID]
		meshSnapshotCache.mu.Unlock()
		if ok && buildNow.Before(cached.expiresAt) {
			return cached, nil
		}
		rawNodes, err := cpnode.ListMeshNodes(context.WithoutCancel(ctx), scope, buildNow.Add(-ofcPeerLifetime), maxMeshNodeFetch)
		if err != nil {
			return meshSnapshotEntry{}, err
		}
		publicNodes := make([]cpnode.OpenFlareNode, 0, len(rawNodes))
		for _, item := range rawNodes {
			if isPublicNodeIP(item.IP) && item.OFCPeerPort != 0 {
				publicNodes = append(publicNodes, item)
			}
		}
		slices.SortFunc(publicNodes, func(a, b cpnode.OpenFlareNode) int {
			return strings.Compare(a.NodeID, b.NodeID)
		})
		edges := buildQuantizedLSDBEdges(publicNodes, buildNow)
		edgesBody, _ := json.Marshal(edges)
		version := resourceDigest(string(edgesBody))
		if len(version) > ofcLSDBVersionLen {
			version = version[:ofcLSDBVersionLen]
		}
		lsdb := protocol.MeshLSDB{
			Version: "spf-" + version,
			TTLSecs: ofcLSDBTTLSecs,
			Edges:   edges,
		}
		lsdbResource, err := inlineResource(lsdb, ofcLSDBRevision)
		if err != nil {
			return meshSnapshotEntry{}, err
		}
		entry := meshSnapshotEntry{
			expiresAt:    meshSnapshotExpiry(buildNow),
			topology:     buildMeshTopology(publicNodes, edges, buildNow),
			lsdbResource: lsdbResource,
		}

		meshSnapshotCache.mu.Lock()
		meshSnapshotCache.entries[ownerID] = entry
		meshSnapshotCache.mu.Unlock()
		return entry, nil
	})
	if err != nil {
		return meshSnapshotEntry{}, err
	}
	return result.(meshSnapshotEntry), nil
}

func describeOFCNeighbors(ctx context.Context, node *cpnode.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	snapshot, err := getOrBuildMeshSnapshot(ctx, node)
	if err != nil {
		return nil, err
	}
	neighbors := snapshot.topology.neighbors(node.NodeID)
	resource, err := inlineResource(neighbors, "")
	return map[string]configResource{ofcNeighborsKey: resource}, err
}

// Expire at a discovery rotation boundary so a cached directory never carries
// an old epoch across the point where peers should change.
func meshSnapshotExpiry(builtAt time.Time) time.Time {
	rotation := builtAt.Truncate(discoveryRotationPeriod).Add(discoveryRotationPeriod)
	expires := builtAt.Add(lsdbCacheTTL)
	if rotation.Before(expires) {
		return rotation
	}
	return expires
}

type meshTopology struct {
	peers []protocol.OFCNeighbor
	byID  map[string]int
	// A nil adjacency list represents a full mesh.
	adj []map[int]struct{}
}

func (topology meshTopology) neighbors(nodeID string) []protocol.OFCNeighbor {
	self, ok := topology.byID[nodeID]
	if !ok || len(topology.peers) <= 1 {
		return nil
	}
	if topology.adj == nil {
		list := make([]protocol.OFCNeighbor, 0, len(topology.peers)-1)
		list = append(list, topology.peers[:self]...)
		return append(list, topology.peers[self+1:]...)
	}
	indices := slices.Sorted(maps.Keys(topology.adj[self]))
	list := make([]protocol.OFCNeighbor, 0, len(indices))
	for _, i := range indices {
		list = append(list, topology.peers[i])
	}
	return list
}

// buildMeshTopology computes a symmetric topology once per owner snapshot.
func buildMeshTopology(nodes []cpnode.OpenFlareNode, edges []protocol.OFCGraphEdge, now time.Time) meshTopology {
	n := len(nodes)
	topology := meshTopology{
		peers: make([]protocol.OFCNeighbor, n),
		byID:  make(map[string]int, n),
	}
	for i, node := range nodes {
		topology.peers[i] = ofcNeighbor(node)
		topology.byID[node.NodeID] = i
	}
	if n <= fullMeshMaxNodes {
		return topology
	}

	adj := make([]map[int]struct{}, n)
	for i := range adj {
		adj[i] = make(map[int]struct{}, maxMeshPeers)
	}
	addEdge := func(u, v int) bool {
		if u == v {
			return false
		}
		if _, exists := adj[u][v]; exists {
			return true
		}
		if len(adj[u]) >= maxMeshPeers || len(adj[v]) >= maxMeshPeers {
			return false
		}
		adj[u][v] = struct{}{}
		adj[v][u] = struct{}{}
		return true
	}

	// 1. Symmetric k=12 local ring (6 predecessors + 6 successors).
	for i := range n {
		for step := 1; step <= ringSideQuota; step++ {
			addEdge(i, (i+step)%n)
		}
	}

	// 2. Lowest-RTT observed edges (prioritizing nearby neighbors up to nearestPeerQuota).
	addNearestObservedEdges(topology.byID, edges, n, addEdge)

	// 3-5. Symmetric long-range chords, rotation, and FNV degree fill.
	addLongRangeMeshEdges(nodes, n, now, addEdge)

	topology.adj = adj
	return topology
}

func addNearestObservedEdges(byID map[string]int, edges []protocol.OFCGraphEdge, n int, addEdge func(u, v int) bool) {
	type weightedPair struct {
		u, v int
		rtt  uint64
	}
	sortedEdges := make([]weightedPair, 0, len(edges))
	for _, e := range edges {
		u, okA := byID[e.A]
		v, okB := byID[e.B]
		if okA && okB && u != v {
			sortedEdges = append(sortedEdges, weightedPair{u: u, v: v, rtt: e.RTTMicros})
		}
	}
	slices.SortFunc(sortedEdges, func(a, b weightedPair) int {
		if a.rtt != b.rtt {
			if a.rtt < b.rtt {
				return -1
			}
			return 1
		}
		if a.u != b.u {
			return a.u - b.u
		}
		return a.v - b.v
	})
	nearestUsed := make([]int, n)
	for _, wp := range sortedEdges {
		if nearestUsed[wp.u] < nearestPeerQuota && nearestUsed[wp.v] < nearestPeerQuota && addEdge(wp.u, wp.v) {
			nearestUsed[wp.u]++
			nearestUsed[wp.v]++
		}
	}
}

func addLongRangeMeshEdges(nodes []cpnode.OpenFlareNode, n int, now time.Time, addEdge func(u, v int) bool) {
	// Symmetric long-range chords keeping diameter <= 3 hops without exceeding maxMeshPeers.
	for i := range n {
		for _, frac := range []int{n / 4, n / 2} {
			if frac > ringSideQuota {
				addEdge(i, (i+frac)%n)
			}
		}
	}

	span := n - ringSideQuota*2 - 1
	if span <= 0 {
		return
	}

	// Periodic symmetric discovery rotation so >25-node clusters probe unobserved peers over time.
	epoch := now.Unix() / int64(discoveryRotationPeriod.Seconds())
	offset := int(((epoch % int64(span)) + int64(span)) % int64(span))
	discoveryStride := ringSideQuota + 1 + offset
	for i := range n {
		addEdge(i, (i+discoveryStride)%n)
	}

	// Symmetric FNV long-range chords filling any remaining degree headroom up to maxMeshPeers.
	for i := range n {
		h := fnv.New32a()
		_, _ = h.Write([]byte(nodes[i].NodeID))
		stride := ringSideQuota + 1 + int(h.Sum32()%uint32(span)) //nolint:gosec // span > 0 and bounded by maxMeshNodeFetch (512)
		addEdge(i, (i+stride)%n)
	}
}

func ofcNeighbor(peer cpnode.OpenFlareNode) protocol.OFCNeighbor {
	return protocol.OFCNeighbor{
		NodeID:      peer.NodeID,
		Address:     net.JoinHostPort(peer.IP, strconv.Itoa(int(peer.OFCPeerPort))),
		Certificate: peer.OFCPeerCertificate,
	}
}
