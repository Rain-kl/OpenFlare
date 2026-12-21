// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/stretchr/testify/require"
)

func resetMeshSnapshotCache() {
	meshSnapshotCache.mu.Lock()
	defer meshSnapshotCache.mu.Unlock()
	clear(meshSnapshotCache.entries)
}

func signedPeerAd(t *testing.T, id string, port uint16, links ...protocol.OFCLinkObservation) *protocol.OFCPeerAdvertisement {
	t.Helper()
	now := time.Now().UTC()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: id},
		DNSNames:     []string{"ofc.openflare.internal"},
		BasicConstraintsValid: true,
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, pub, key)
	require.NoError(t, err)
	return &protocol.OFCPeerAdvertisement{
		Port:             port,
		GRPCPort:         port,
		Certificate:      base64.StdEncoding.EncodeToString(der),
		SPFSupported:     true,
		GRPCSupported:    true,
		QuicV2Supported:  true,
		ComputeSupported: true,
		TunnelSupported:  true,
		Links:            links,
	}
}

func publishMeshNode(t *testing.T, ctx context.Context, node cpnode.OpenFlareNode, report *protocol.OFCPeerAdvertisement) *cpnode.OpenFlareNode {
	t.Helper()
	require.NoError(t, cpnode.CreateNode(ctx, &node))
	previous := node
	applyOFCPeerAndCapabilities(ctx, &node, report)
	updateNodeCapability(ctx, &node, protocol.TunnelIngressCapability, report != nil && report.TunnelSupported)
	require.NoError(t, persistNodeRuntime(ctx, &previous, &node))
	stored, err := cpnode.GetNodeByNodeID(ctx, node.NodeID)
	require.NoError(t, err)
	return stored
}

func TestMeshHeartbeatDirectoryAndQuantizedLSDB(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	now := time.Now().UTC()

	makeNode := func(id string, regionName string, ip string) cpnode.OpenFlareNode {
		return cpnode.OpenFlareNode{
			OwnerUserID:       1,
			NodeID:            id,
			GeoName:           regionName,
			AccessToken:       "test-" + id,
			IP:                ip,
			OFCPeerListenPort: 19943,
			Engine:            enginePingora,
			NodeType:          nodeTypeEdge,
			LastSeenAt:        &now,
		}
	}

	// Accepts link observations without ConnectionID (gRPC/QUIC dual-stack probes) and rejects invalid/self links.
	targetReport := signedPeerAd(t, "edge-b", 19943,
		protocol.OFCLinkObservation{NodeID: "edge-a", RTTMicros: 2800},
		protocol.OFCLinkObservation{NodeID: "edge-b", RTTMicros: 1200},             // self: dropped
		protocol.OFCLinkObservation{NodeID: "edge-c", RTTMicros: 0},                // zero RTT: dropped
		protocol.OFCLinkObservation{NodeID: "edge-c", RTTMicros: 2000, LostPackets: 2}, // lost > sent: dropped
	)
	target := publishMeshNode(t, ctx, makeNode("edge-b", "US", "8.8.8.2"), targetReport)
	require.EqualValues(t, 19943, target.OFCPeerPort)
	var links []protocol.OFCLinkObservation
	require.NoError(t, json.Unmarshal([]byte(target.OFCPeerLinksJSON), &links))
	require.Equal(t, []protocol.OFCLinkObservation{{NodeID: "edge-a", RTTMicros: 2800}}, links)

	// edge-a in JP and edge-c in DE should still form a full mesh (ignoring GeoName/region).
	edgeA := publishMeshNode(t, ctx, makeNode("edge-a", "JP", "8.8.8.1"),
		signedPeerAd(t, "edge-a", 19943, protocol.OFCLinkObservation{NodeID: "edge-b", RTTMicros: 7100}))
	edgeC := publishMeshNode(t, ctx, makeNode("edge-c", "DE", "8.8.8.3"), signedPeerAd(t, "edge-c", 19943))

	// Invalid peer port / cert / non-edge roles are rejected.
	require.Zero(t, publishMeshNode(t, ctx, makeNode("bad-cn", "US", "8.8.8.4"), signedPeerAd(t, "wrong-id", 19943)).OFCPeerPort)
	require.Zero(t, publishMeshNode(t, ctx, makeNode("bad-port", "US", "8.8.8.5"), signedPeerAd(t, "bad-port", 19944)).OFCPeerPort)
	execNode := makeNode("exec-1", "US", "8.8.8.6")
	execNode.NodeType = cpnode.OpenFlareComputeNodeType
	require.Zero(t, publishMeshNode(t, ctx, execNode, signedPeerAd(t, "exec-1", 19943)).OFCPeerPort)

	// Full mesh returns all peers across regions.
	resetMeshSnapshotCache()
	neighborsRes, err := describeOFCNeighbors(ctx, target)
	require.NoError(t, err)
	var neighbors []protocol.OFCNeighbor
	require.NoError(t, json.Unmarshal([]byte(neighborsRes[ofcNeighborsKey].InlineJSON), &neighbors))
	require.Len(t, neighbors, 2)
	require.ElementsMatch(t, []string{"edge-a", "edge-c"}, []string{neighbors[0].NodeID, neighbors[1].NodeID})
	require.Equal(t, "8.8.8.1:19943", neighbors[0].Address)

	// Quantized LSDB snapshot with revision spf.v1 and 5ms rounding (max(2800, 7100) = 7100 -> 10000us).
	graphRes, err := describeOFCGraph(ctx, edgeC)
	require.NoError(t, err)
	require.Equal(t, ofcLSDBRevision, graphRes[ofcGraphKey].Revision)
	var lsdb protocol.MeshLSDB
	require.NoError(t, json.Unmarshal([]byte(graphRes[ofcGraphKey].InlineJSON), &lsdb))
	require.NotEmpty(t, lsdb.Version)
	require.EqualValues(t, ofcLSDBTTLSecs, lsdb.TTLSecs)
	require.Equal(t, []protocol.OFCGraphEdge{{
		A:              "edge-a",
		B:              "edge-b",
		RTTMicros:      10_000,
		ValidUntilUnix: edgeA.OFCPeerLinksAt.Add(ofcPeerLifetime).Unix(),
		ACertificate:   resourceDigest(edgeA.OFCPeerCertificate),
		BCertificate:   resourceDigest(target.OFCPeerCertificate),
		Cache:          true,
		Compute:        true,
		Tunnel:         true,
	}}, lsdb.Edges)

	// Snapshot cache reuses the snapshot within lsdbCacheTTL.
	cachedVersion := lsdb.Version
	_ = publishMeshNode(t, ctx, makeNode("edge-d", "SG", "8.8.8.9"), signedPeerAd(t, "edge-d", 19943))
	cachedRes, err := describeOFCNeighbors(ctx, target)
	require.NoError(t, err)
	require.Equal(t, neighborsRes[ofcNeighborsKey].SHA256, cachedRes[ofcNeighborsKey].SHA256)
	resetMeshSnapshotCache()
	refreshedRes, err := describeOFCNeighbors(ctx, target)
	require.NoError(t, err)
	var refreshed []protocol.OFCNeighbor
	require.NoError(t, json.Unmarshal([]byte(refreshedRes[ofcNeighborsKey].InlineJSON), &refreshed))
	require.Len(t, refreshed, 3)
	require.NotEmpty(t, cachedVersion)

	// ObservedOFCGraph reports confirmed owner links for topology view.
	observed := ObservedOFCGraph([]cpnode.OpenFlareNode{*edgeA, *target, *edgeC}, now)
	require.Len(t, observed, 1)
	require.Equal(t, "edge-a", observed[0].A)
	require.Equal(t, "edge-b", observed[0].B)
	require.EqualValues(t, 10_000, observed[0].RTTMicros)
}

func TestSmallWorldBoundedMeshForMoreThan25Nodes(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	now := time.Now().UTC()

	const totalNodes = 30
	nodes := make([]cpnode.OpenFlareNode, 0, totalNodes)
	for i := range totalNodes {
		id := fmt.Sprintf("node-%02d", i)
		node := publishMeshNode(t, ctx, cpnode.OpenFlareNode{
			OwnerUserID:       1,
			NodeID:            id,
			GeoName:           fmt.Sprintf("region-%d", i%4+1),
			AccessToken:       "tok-" + id,
			IP:                fmt.Sprintf("8.8.8.%d", i+1),
			OFCPeerListenPort: 19943,
			Engine:            enginePingora,
			NodeType:          nodeTypeEdge,
			LastSeenAt:        &now,
		}, signedPeerAd(t, id, 19943))
		require.EqualValues(t, 19943, node.OFCPeerPort)
		nodes = append(nodes, *node)
	}

	resetMeshSnapshotCache()
	adj := make(map[string][]string, totalNodes)
	for i := range nodes {
		res, err := describeOFCNeighbors(ctx, &nodes[i])
		require.NoError(t, err)
		var peers []protocol.OFCNeighbor
		require.NoError(t, json.Unmarshal([]byte(res[ofcNeighborsKey].InlineJSON), &peers))
		require.NotEmpty(t, peers)
		require.LessOrEqual(t, len(peers), maxMeshPeers)
		for _, peer := range peers {
			adj[nodes[i].NodeID] = append(adj[nodes[i].NodeID], peer.NodeID)
		}
	}

	// Verify symmetry and <= 3 hop small-world diameter across all pairs.
	for u, list := range adj {
		for _, v := range list {
			require.True(t, slices.Contains(adj[v], u), "peer link %s -> %s must be symmetric", u, v)
		}
		dist := map[string]int{u: 0}
		queue := []string{u}
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			for _, next := range adj[curr] {
				if _, seen := dist[next]; !seen {
					dist[next] = dist[curr] + 1
					queue = append(queue, next)
				}
			}
		}
		require.Len(t, dist, totalNodes)
		for target, hops := range dist {
			require.LessOrEqual(t, hops, 3, "pair %s -> %s exceeded 3-hop small-world bound", u, target)
		}
	}
}

func TestMeshSnapshotCacheSingleflightAndPrecomputedLSDB(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	now := time.Now().UTC()

	var nodes []*cpnode.OpenFlareNode
	for i := range 3 {
		id := fmt.Sprintf("sf-node-%d", i)
		n := publishMeshNode(t, ctx, cpnode.OpenFlareNode{
			OwnerUserID:       1,
			NodeID:            id,
			AccessToken:       "tok-" + id,
			IP:                fmt.Sprintf("8.8.9.%d", i+1),
			OFCPeerListenPort: 19943,
			Engine:            enginePingora,
			NodeType:          nodeTypeEdge,
			LastSeenAt:        &now,
		}, signedPeerAd(t, id, 19943))
		nodes = append(nodes, n)
	}

	resetMeshSnapshotCache()
	results := make([]map[string]configResource, len(nodes))
	errs := make([]error, len(nodes))
	done := make(chan int, len(nodes))
	for i, n := range nodes {
		go func(idx int, node *cpnode.OpenFlareNode) {
			results[idx], errs[idx] = describeOFCGraph(ctx, node)
			done <- idx
		}(i, n)
	}
	for range nodes {
		<-done
	}
	for i := range nodes {
		require.NoError(t, errs[i])
		require.Equal(t, results[0][ofcGraphKey].SHA256, results[i][ofcGraphKey].SHA256)
		require.Equal(t, ofcLSDBRevision, results[i][ofcGraphKey].Revision)
	}
}

func TestSmallWorldDiscoveryRotatesUnknownPeersAcrossEpochs(t *testing.T) {
	const totalNodes = 36
	nodes := make([]cpnode.OpenFlareNode, 0, totalNodes)
	for i := range totalNodes {
		id := fmt.Sprintf("rot-node-%02d", i)
		nodes = append(nodes, cpnode.OpenFlareNode{
			OwnerUserID: 1,
			NodeID:      id,
			IP:          fmt.Sprintf("8.8.10.%d", i+1),
			OFCPeerPort: 19943,
		})
	}

	collectSet := func(when time.Time) (map[string]struct{}, map[string][]string) {
		adj := make(map[string][]string, totalNodes)
		topology := buildMeshTopology(nodes, nil, when)
		for _, node := range nodes {
			peers := topology.neighbors(node.NodeID)
			require.LessOrEqual(t, len(peers), maxMeshPeers)
			for _, peer := range peers {
				adj[node.NodeID] = append(adj[node.NodeID], peer.NodeID)
			}
		}
		// Symmetry + <= 3 hop diameter hold in every discovery epoch.
		for u, list := range adj {
			for _, v := range list {
				require.True(t, slices.Contains(adj[v], u), "link %s -> %s must stay symmetric", u, v)
			}
			dist := map[string]int{u: 0}
			queue := []string{u}
			for len(queue) > 0 {
				curr := queue[0]
				queue = queue[1:]
				for _, next := range adj[curr] {
					if _, seen := dist[next]; !seen {
						dist[next] = dist[curr] + 1
						queue = append(queue, next)
					}
				}
			}
			require.Len(t, dist, totalNodes)
			for _, hops := range dist {
				require.LessOrEqual(t, hops, 3)
			}
		}
		firstSet := make(map[string]struct{}, len(adj[nodes[0].NodeID]))
		for _, id := range adj[nodes[0].NodeID] {
			firstSet[id] = struct{}{}
		}
		return firstSet, adj
	}

	base := time.Unix(1_700_000_000, 0).UTC()
	epoch0, _ := collectSet(base)
	epoch1, _ := collectSet(base.Add(discoveryRotationPeriod))
	epoch2, _ := collectSet(base.Add(2 * discoveryRotationPeriod))

	require.NotEqual(t, epoch0, epoch1, "adjacent discovery epochs must rotate probed peers")
	require.NotEqual(t, epoch1, epoch2, "subsequent discovery epochs must keep rotating")
}

func TestMeshSnapshotExpiryAcrossDiscoveryRotation(t *testing.T) {
	boundary := time.Unix(1_800_000_000, 0).UTC()
	require.Equal(t, boundary, meshSnapshotExpiry(boundary.Add(-time.Millisecond)))
	require.Equal(t, boundary.Add(lsdbCacheTTL), meshSnapshotExpiry(boundary))

	nodes := make([]cpnode.OpenFlareNode, 36)
	for i := range nodes {
		nodes[i] = cpnode.OpenFlareNode{NodeID: fmt.Sprintf("rot-node-%02d", i), IP: "8.8.8.8", OFCPeerPort: 19943}
	}
	oldTopology := buildMeshTopology(nodes, nil, boundary.Add(-time.Millisecond))
	newTopology := buildMeshTopology(nodes, nil, meshSnapshotExpiry(boundary.Add(-time.Millisecond)))
	require.NotEqual(t, oldTopology.neighbors(nodes[0].NodeID), newTopology.neighbors(nodes[0].NodeID))
}

func BenchmarkMeshNeighborFanout(b *testing.B) {
	const totalNodes, readers = 512, 24
	nodes := make([]cpnode.OpenFlareNode, totalNodes)
	for i := range nodes {
		nodes[i] = cpnode.OpenFlareNode{
			NodeID:      fmt.Sprintf("node-%03d", i),
			IP:          fmt.Sprintf("192.0.%d.%d", i/256, i%256),
			OFCPeerPort: 19943,
		}
	}
	edges := make([]protocol.OFCGraphEdge, 0, totalNodes*4)
	for i, node := range nodes {
		for stride := 7; stride <= 10; stride++ {
			edges = append(edges, protocol.OFCGraphEdge{
				A: node.NodeID, B: nodes[(i+stride)%totalNodes].NodeID, RTTMicros: uint64(1000 + stride*10),
			})
		}
	}
	now := time.Unix(1_800_000_000, 0).UTC()
	b.ReportAllocs()
	for b.Loop() {
		topology := buildMeshTopology(nodes, edges, now)
		for _, node := range nodes[:readers] {
			if len(topology.neighbors(node.NodeID)) == 0 {
				b.Fatal("expected at least one neighbor")
			}
		}
	}
}
