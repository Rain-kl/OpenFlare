// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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
	"strconv"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestOFCHeartbeatDirectory(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	now := time.Now().UTC()
	makeNode := func(id string) model.OpenFlareNode {
		return model.OpenFlareNode{
			OwnerUserID: 1, NodeID: id, AccessToken: "test-" + id, IP: "8.8.8.8", OFCPeerListenPort: 9443,
			Engine: enginePingora, NodeType: nodeTypeEdge, LastSeenAt: &now,
		}
	}
	ad := func(id string, port uint16) *protocol.OFCPeerAdvertisement {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		certificate := &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: id},
			DNSNames: []string{"ofc.openflare.internal"}, BasicConstraintsValid: true,
			NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature,
		}
		der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, pub, key)
		require.NoError(t, err)
		return &protocol.OFCPeerAdvertisement{Port: port, Certificate: base64.StdEncoding.EncodeToString(der)}
	}
	publish := func(node model.OpenFlareNode, report *protocol.OFCPeerAdvertisement) *model.OpenFlareNode {
		require.NoError(t, repository.CreateOpenFlareNode(ctx, &node))
		previous := node
		applyOFCPeer(ctx, &node, report)
		updateNodeCapability(ctx, &node, ofcProbeCapability, node.OFCPeerPort != 0 && report.ProbeSupported)
		require.NoError(t, persistNodeRuntime(ctx, &previous, &node))
		stored, err := repository.GetOpenFlareNodeByNodeID(ctx, node.NodeID)
		require.NoError(t, err)
		return stored
	}

	targetReport := ad("n50", 9443)
	targetReport.ProbeSupported = true
	targetReport.Links = []protocol.OFCLinkObservation{
		{NodeID: "n30", ConnectionID: "00112233445566778899aabbccddeeff", RTTMicros: 2800, SentPackets: 18, LostPackets: 1},
		{NodeID: "n60", ConnectionID: "aabbccddeeff00112233445566778899", RTTMicros: 1200, SentPackets: 3, Probe: true},
		{NodeID: "n50", RTTMicros: 2500},
		{NodeID: "n20", RTTMicros: 2000, LostPackets: 2},
	}
	target := publish(makeNode("n50"), targetReport)
	require.EqualValues(t, 9443, target.OFCPeerPort)
	var links []protocol.OFCLinkObservation
	require.NoError(t, json.Unmarshal([]byte(target.OFCPeerLinksJSON), &links))
	require.Equal(t, targetReport.Links[:2], links)
	for _, id := range []string{"n10", "n20", "n30", "n60", "n70", "n80"} {
		report := ad(id, 9443)
		if id == "n30" {
			reverse := targetReport.Links[0]
			reverse.NodeID, reverse.RTTMicros = target.NodeID, 3000
			report.Links = []protocol.OFCLinkObservation{reverse}
		}
		if id == "n60" {
			reverse := targetReport.Links[1]
			reverse.NodeID = target.NodeID
			report.ProbeSupported = true
			report.Links = []protocol.OFCLinkObservation{reverse}
		}
		if id == "n80" {
			report.ProbeSupported = true
		}
		require.EqualValues(t, 9443, publish(makeNode(id), report).OFCPeerPort)
	}
	require.Zero(t, publish(makeNode("n41"), ad("n42", 9443)).OFCPeerPort)
	require.Zero(t, publish(makeNode("n42"), ad("n42", 9444)).OFCPeerPort)
	for _, role := range []string{"relay", "connector", model.OpenFlareComputeNodeType} {
		node := makeNode(role)
		node.NodeType = role
		require.Zero(t, publish(node, ad(role, 9443)).OFCPeerPort)
	}
	stale := makeNode("n71")
	then := now.Add(-time.Minute)
	stale.LastSeenAt = &then
	publish(stale, ad("n71", 9443))
	quarantined := makeNode("n51")
	quarantined.QuarantinedAt = &now
	require.Zero(t, publish(quarantined, ad("n51", 9443)).OFCPeerPort)

	resources, err := describeOFCNeighbors(ctx, target)
	require.NoError(t, err)
	var neighbors []protocol.OFCNeighbor
	require.NoError(t, json.Unmarshal([]byte(resources[ofcNeighborsKey].InlineJSON), &neighbors))
	var ids []string
	for _, neighbor := range neighbors {
		ids = append(ids, neighbor.NodeID)
	}
	require.Equal(t, []string{"n30", "n20", "n60", "n70"}, ids)
	probeResources, err := describeOFCProbe(ctx, target)
	require.NoError(t, err)
	var probe protocol.OFCNeighbor
	require.NoError(t, json.Unmarshal([]byte(probeResources[ofcProbeKey].InlineJSON), &probe))
	require.Equal(t, "n80", probe.NodeID)
	probePeer, err := repository.GetOpenFlareNodeByNodeID(ctx, probe.NodeID)
	require.NoError(t, err)
	probeResources, err = describeOFCProbe(ctx, probePeer)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(probeResources[ofcProbeKey].InlineJSON), &probe))
	require.Equal(t, target.NodeID, probe.NodeID)
	fillOwners, err := describeOFCFillOwners(ctx, target)
	require.NoError(t, err)
	require.JSONEq(t, `["n10","n20","n30","n50","n60","n70","n80"]`, fillOwners[ofcFillOwnersKey].InlineJSON)
	neighbor, err := repository.GetOpenFlareNodeByNodeID(ctx, "n30")
	require.NoError(t, err)
	otherView, err := describeOFCFillOwners(ctx, neighbor)
	require.NoError(t, err)
	require.Equal(t, fillOwners[ofcFillOwnersKey].SHA256, otherView[ofcFillOwnersKey].SHA256)
	neighbor.OwnerUserID = 0
	otherView, err = describeOFCFillOwners(ctx, neighbor)
	require.NoError(t, err)
	require.Empty(t, otherView)
	require.Empty(t, neighbor.OFCScope().Key())
	graph, err := describeOFCGraph(ctx, target)
	require.NoError(t, err)
	var edges []protocol.OFCGraphEdge
	require.NoError(t, json.Unmarshal([]byte(graph[ofcGraphKey].InlineJSON), &edges))
	peer, err := repository.GetOpenFlareNodeByNodeID(ctx, "n30")
	require.NoError(t, err)
	expires := target.OFCPeerLinksAt.Add(ofcPeerLifetime)
	if peer.OFCPeerLinksAt.Before(*target.OFCPeerLinksAt) {
		expires = peer.OFCPeerLinksAt.Add(ofcPeerLifetime)
	}
	require.Equal(t, []protocol.OFCGraphEdge{{
		A: "n30", B: target.NodeID, ConnectionID: targetReport.Links[0].ConnectionID, RTTMicros: 3000,
		ValidUntilUnix: expires.Unix(),
	}}, edges)
	require.Empty(t, graph[ofcGraphKey].Revision)
	updateNodeCapability(ctx, target, ofcTopologyGraphCapability, true)
	graph, err = describeOFCGraph(ctx, target)
	require.NoError(t, err)
	require.Equal(t, ofcTwoHopRevision, graph[ofcGraphKey].Revision)
	require.NoError(t, json.Unmarshal([]byte(graph[ofcGraphKey].InlineJSON), &edges))
	require.Equal(t, resourceDigest(peer.OFCPeerCertificate), edges[0].ACertificate)
	require.Equal(t, resourceDigest(target.OFCPeerCertificate), edges[0].BCertificate)
	require.NoError(t, repository.UpdateOpenFlareNodeColumns(ctx, peer, map[string]any{"ofc_peer_links_at": then}))
	graph, err = describeOFCGraph(ctx, target)
	require.NoError(t, err)
	require.Equal(t, "[]", graph[ofcGraphKey].InlineJSON)
	previous := *target
	applyOFCPeer(ctx, target, ad("n50", 9443))
	require.NoError(t, persistNodeRuntime(ctx, &previous, target))
	stored, err := repository.GetOpenFlareNodeByNodeID(ctx, target.NodeID)
	require.NoError(t, err)
	require.Empty(t, stored.OFCPeerLinksJSON)

	previousPeer := *peer
	applyNodeRuntime(ctx, peer, protocol.NodePayload{IP: "1.1.1.1", Engine: enginePingora, OFCPeer: ad(peer.NodeID, 9443)}, true)
	require.NoError(t, persistNodeRuntime(ctx, &previousPeer, peer))
	neighbors, err = listOFCNeighbors(ctx, target, time.Now().UTC().Add(-ofcPeerLifetime))
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(neighbors, func(neighbor protocol.OFCNeighbor) bool {
		return neighbor.NodeID == peer.NodeID && neighbor.Address == "1.1.1.1:9443"
	}))

	first, second, foreign := makeNode("owner-a"), makeNode("owner-b"), makeNode("owner-c")
	first.OwnerUserID, second.OwnerUserID, foreign.OwnerUserID = 101, 101, 202
	firstOwner := publish(first, ad(first.NodeID, 9443))
	secondOwner := publish(second, ad(second.NodeID, 9443))
	publish(foreign, ad(foreign.NodeID, 9443))
	unownedA, unownedB := makeNode("unowned-a"), makeNode("unowned-b")
	unownedA.OwnerUserID, unownedB.OwnerUserID = 0, 0
	require.Zero(t, publish(unownedA, ad(unownedA.NodeID, 9443)).OFCPeerPort)
	require.Zero(t, publish(unownedB, ad(unownedB.NodeID, 9443)).OFCPeerPort)
	neighbors, err = listOFCNeighbors(ctx, firstOwner, time.Now().UTC().Add(-ofcPeerLifetime))
	require.NoError(t, err)
	require.Len(t, neighbors, 1)
	require.Equal(t, secondOwner.NodeID, neighbors[0].NodeID)
	fillOwners, err = describeOFCFillOwners(ctx, firstOwner)
	require.NoError(t, err)
	require.JSONEq(t, `["owner-a","owner-b"]`, fillOwners[ofcFillOwnersKey].InlineJSON)
	otherView, err = describeOFCFillOwners(ctx, secondOwner)
	require.NoError(t, err)
	require.Equal(t, fillOwners[ofcFillOwnersKey].SHA256, otherView[ofcFillOwnersKey].SHA256)
}

func TestOFCAdaptiveTopologyHandover(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	controlStore := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: controlStore.Addr()})
	previousRedis := db.Redis
	db.Redis = client
	t.Cleanup(func() {
		db.Redis = previousRedis
		require.NoError(t, client.Close())
	})

	policy := model.OFCPolicy{AdaptiveTopology: true}
	ctx, now := context.WithValue(t.Context(), ofcPolicyKey{}, policy), time.Now().UTC()
	nodes := make([]model.OpenFlareNode, 11)
	reports := make([][]protocol.OFCLinkObservation, len(nodes))
	for i := range nodes {
		nodes[i] = model.OpenFlareNode{
			OwnerUserID: 101, NodeID: fmt.Sprintf("n%02d", i), IP: "8.8.8.8", IPManualOverride: true, Engine: enginePingora,
			NodeType: nodeTypeEdge, LastSeenAt: &now, OFCPeerPort: 9443,
			OFCPeerCertificate: fmt.Sprintf("fixture-certificate-%d", i),
			CapabilitiesJSON:   `["ofc-probe.v1","ofc-topology.v1","ofc-topology-graph.v1"]`,
		}
	}
	addLink := func(a, b int, rtt uint64, probe, staging bool) string {
		session := fmt.Sprintf("%032x", a*len(nodes)+b)
		report := protocol.OFCLinkObservation{
			NodeID: nodes[b].NodeID, ConnectionID: session, RTTMicros: rtt, Probe: probe, Staging: staging,
		}
		reports[a] = append(reports[a], report)
		report.NodeID = nodes[a].NodeID
		reports[b] = append(reports[b], report)
		return session
	}
	for i := range nodes {
		if i+1 < len(nodes) {
			addLink(i, i+1, 8_000, false, false)
		}
		if i+2 < len(nodes) {
			rtt := uint64(20_000)
			if i == 1 || i == 7 {
				rtt = 50_000
			}
			addLink(i, i+2, rtt, false, false)
		}
	}
	changeLink := func(node, peer int, session string, staging bool) {
		for i := range reports[node] {
			if reports[node][i].NodeID == nodes[peer].NodeID {
				reports[node][i].Probe = false
				reports[node][i].Staging = staging
				reports[node][i].ConnectionID = session
			}
		}
	}
	setObservations := func(i int) {
		body, err := json.Marshal(reports[i])
		require.NoError(t, err)
		nodes[i].OFCPeerLinksJSON, nodes[i].OFCPeerLinksAt = string(body), &now
	}
	addLink(3, 7, 3_000, true, false)
	for i := range nodes {
		setObservations(i)
		require.NoError(t, repository.CreateOpenFlareNode(ctx, &nodes[i]))
	}
	view := func(i int) *protocol.OFCTopologyDirectory {
		resources, err := describeOFCTopology(ctx, &nodes[i])
		require.NoError(t, err)
		resource, ok := resources[ofcTopologyKey]
		if !ok {
			return nil
		}
		var directory protocol.OFCTopologyDirectory
		require.NoError(t, json.Unmarshal([]byte(resource.InlineJSON), &directory))
		return &directory
	}
	update := func(i int) {
		setObservations(i)
		require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &nodes[i], "ofc_peer_links_json", "ofc_peer_links_at"))
	}
	graphEdge := func(root, a, b int) (protocol.OFCGraphEdge, bool) {
		resources, err := describeOFCGraph(ctx, &nodes[root])
		require.NoError(t, err)
		resource := resources[ofcGraphKey]
		require.Equal(t, ofcTwoHopRevision, resource.Revision)
		var edges []protocol.OFCGraphEdge
		require.NoError(t, json.Unmarshal([]byte(resource.InlineJSON), &edges))
		for _, edge := range edges {
			if edge.A == nodes[a].NodeID && edge.B == nodes[b].NodeID {
				return edge, true
			}
		}
		return protocol.OFCGraphEdge{}, false
	}

	refreshOFCTopology(ctx, &nodes[3])
	require.Equal(t, "n07", view(3).Staging.NodeID)
	require.Equal(t, "n03", view(7).Staging.NodeID)
	require.Contains(t, ofcNeighborIDs(view(3).Neighbors), "n01")
	require.Contains(t, ofcNeighborIDs(view(7).Neighbors), "n09")
	require.Nil(t, view(9))

	session := "aabbccddeeff00112233445566778899"
	changeLink(3, 7, session, true)
	update(3)
	controlStore.FastForward(ofcTopologyTick)
	refreshOFCTopology(ctx, &nodes[3])
	require.NotNil(t, view(3).Staging, "one staged report cannot retire the old connections")
	changeLink(7, 3, session, true)
	update(7)
	controlStore.FastForward(ofcTopologyTick)
	refreshOFCTopology(ctx, &nodes[7])
	left, right, displaced := view(3), view(7), view(9)
	require.Nil(t, left.Staging)
	require.Equal(t, []string{"n02", "n04", "n05", "n07"}, ofcNeighborIDs(left.Neighbors))
	require.Equal(t, []string{"n06", "n05", "n08", "n03"}, ofcNeighborIDs(right.Neighbors))
	require.Equal(t, []string{"n08", "n10"}, ofcNeighborIDs(displaced.Neighbors))
	require.NotEmpty(t, right.DrainLink)
	require.Equal(t, right.DrainLink, displaced.DrainLink)
	_, seen := graphEdge(3, 3, 7)
	require.False(t, seen, "the committed directory still needs normal data reports from both ends")
	_, seen = graphEdge(7, 7, 9)
	require.False(t, seen, "retired edge must stay out while both heartbeats still report it")
	reports[3] = slices.DeleteFunc(reports[3], func(link protocol.OFCLinkObservation) bool { return link.NodeID == "n01" })
	changeLink(3, 7, session, false)
	update(3)
	_, seen = graphEdge(3, 3, 7)
	require.False(t, seen)
	reports[7] = slices.DeleteFunc(reports[7], func(link protocol.OFCLinkObservation) bool { return link.NodeID == "n09" })
	changeLink(7, 3, session, false)
	update(7)
	for _, root := range []int{3, 7, 8} {
		edge, present := graphEdge(root, 3, 7)
		require.True(t, present, "root %d", root)
		require.True(t, edge.Adaptive)
		require.True(t, edge.TopologyGraph)
		require.Equal(t, session, edge.ConnectionID)
		edge, present = graphEdge(root, 7, 8)
		require.True(t, present, "root %d", root)
		require.True(t, edge.TopologyGraph)
		_, present = graphEdge(root, 7, 9)
		require.False(t, present, "retired edge must stay out while heartbeats still report it")
	}
	nodes[8].CapabilitiesJSON = `["ofc-topology.v1"]`
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &nodes[8], "capabilities_json"))
	mixed, seen := graphEdge(3, 7, 8)
	require.True(t, seen)
	require.False(t, mixed.TopologyGraph, "the route must avoid a destination on the legacy graph")

	for _, id := range []int{0, 2, 3, 7} {
		nodes[id].CapabilitiesJSON = `["ofc-topology.v1","ofc-topology-graph.v1","three-hop.v1"]`
		require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &nodes[id], "capabilities_json"))
	}
	for _, root := range []int{0, 2, 3, 7} {
		resources, err := describeOFCGraph(ctx, &nodes[root])
		require.NoError(t, err)
		resource := resources[ofcGraphKey]
		require.Equal(t, ofcThreeHopRevision, resource.Revision)
		var edges []protocol.OFCGraphEdge
		require.NoError(t, json.Unmarshal([]byte(resource.InlineJSON), &edges))
		for _, link := range []ofcPair{{"n00", "n02"}, {"n02", "n03"}, {"n03", "n07"}} {
			require.True(t, slices.ContainsFunc(edges, func(edge protocol.OFCGraphEdge) bool {
				return edge.ThreeHop && (ofcPair{edge.A, edge.B}) == link
			}), "node %d must verify the complete route", root)
		}
	}

	reports[8] = slices.DeleteFunc(reports[8], func(link protocol.OFCLinkObservation) bool { return link.NodeID == "n09" })
	update(8)
	controlStore.FastForward(ofcTopologyTick)
	refreshOFCTopology(ctx, &nodes[7])
	require.Nil(t, view(3), "loss of the protected path restores the legacy authorization")
	require.Nil(t, view(9))
}

func ofcNeighborIDs(neighbors []protocol.OFCNeighbor) []string {
	ids := make([]string, 0, len(neighbors))
	for _, neighbor := range neighbors {
		ids = append(ids, neighbor.NodeID)
	}
	return ids
}

func TestOFCOwnerBoundaryExcludesUnownedAndCrossOwner(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	now := time.Now().UTC()
	observations := func(peers ...protocol.OFCLinkObservation) string {
		body, err := json.Marshal(peers)
		require.NoError(t, err)
		return string(body)
	}
	sample := func(peer string, session int, backbone bool) protocol.OFCLinkObservation {
		return protocol.OFCLinkObservation{NodeID: peer, ConnectionID: fmt.Sprintf("%032x", session), RTTMicros: 2200, Backbone: backbone}
	}
	nodes := []model.OpenFlareNode{
		{OwnerUserID: 0, NodeID: "unowned-a", OFCPeerLinksJSON: observations(sample("unowned-b", 1, false))},
		{OwnerUserID: 0, NodeID: "unowned-b", OFCPeerLinksJSON: observations(sample("unowned-a", 1, false))},
		{OwnerUserID: 101, NodeID: "owner1-a", OFCPeerLinksJSON: observations(sample("owner1-b", 2, false), sample("owner2-a", 3, false), sample("owner1-bb", 4, true))},
		{OwnerUserID: 101, NodeID: "owner1-b", OFCPeerLinksJSON: observations(sample("owner1-a", 2, false))},
		{OwnerUserID: 101, NodeID: "owner1-bb", OFCPeerLinksJSON: observations(sample("owner1-a", 4, true))},
		{OwnerUserID: 202, NodeID: "owner2-a", OFCPeerLinksJSON: observations(sample("owner1-a", 3, false))},
	}
	for i := range nodes {
		nodes[i].IP, nodes[i].IPManualOverride, nodes[i].Engine, nodes[i].NodeType = "8.8.8.8", true, enginePingora, nodeTypeEdge
		nodes[i].LastSeenAt, nodes[i].OFCPeerPort, nodes[i].OFCPeerLinksAt = &now, 9443, &now
		nodes[i].OFCPeerCertificate = "cert-" + nodes[i].NodeID
		require.NoError(t, repository.CreateOpenFlareNode(t.Context(), &nodes[i]))
	}
	edges := ObservedOFCGraph(nodes, now)
	require.Len(t, edges, 1)
	require.Equal(t, "owner1-a", edges[0].A)
	require.Equal(t, "owner1-b", edges[0].B)

	unowned := nodes[0]
	require.False(t, ofcEligible(&unowned))
	resources, err := describeOFCNeighbors(t.Context(), &unowned)
	require.NoError(t, err)
	require.Empty(t, resources)
	fillOwners, err := describeOFCFillOwners(t.Context(), &unowned)
	require.NoError(t, err)
	require.Empty(t, fillOwners)
	graph, err := describeOFCGraph(t.Context(), &unowned)
	require.NoError(t, err)
	require.Empty(t, graph)
}

func TestOFCProbeMatchingUsesBoundedSymmetricWindows(t *testing.T) {
	window := make([]model.OpenFlareNode, 1000)
	for i := range window {
		window[i] = model.OpenFlareNode{
			NodeID: fmt.Sprintf("edge-%04d", i), IP: "8.8.8.8",
			CapabilitiesJSON: `["ofc-probe.v1"]`,
		}
	}
	const radius = 2 * ofcProbeRadius
	pick := func(i int, round string) int {
		start := max(0, i-radius)
		result := selectOFCProbe(window[start:min(len(window), i+radius+1)], i-start, round)
		if result < 0 {
			return -1
		}
		return start + result
	}
	distinct := make(map[int]struct{})
	for i := range 40 {
		round := strconv.Itoa(i)
		if candidate := pick(500, round); candidate >= 0 {
			distinct[candidate] = struct{}{}
		}
		for member := range window {
			candidate := pick(member, round)
			if candidate >= 0 && pick(candidate, round) != member {
				t.Fatalf("round %s: member %d has a non-reciprocal assignment to %d", round, member, candidate)
			}
		}
	}
	require.Greater(t, len(distinct), 1)
}
