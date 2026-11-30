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

	"github.com/Rain-kl/Wavelet/internal/infra/config"
	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestOFCHeartbeatDirectory(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&model.OpenFlarePerformancePolicy{}))
	defaultKey := model.DefaultPerformancePolicyKey
	require.NoError(t, repository.CreatePerformancePolicy(ctx, &model.OpenFlarePerformancePolicy{
		Name: "OFC", PresetKey: &defaultKey, SettingsJSON: `{"ofc_peer_port":9443}`,
	}))
	now := time.Now()
	makeNode := func(id string) model.OpenFlareNode {
		return model.OpenFlareNode{
			NodeID: id, AccessToken: "test-" + id, IP: "8.8.8.8", IPManualOverride: true,
			Engine: enginePingora, NodeType: nodeTypeEdge, NetworkGroup: "test-group", LastSeenAt: &now,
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
	previousProbeGroup := config.Config.OFCProbeGroup
	config.Config.OFCProbeGroup = target.NetworkGroup
	t.Cleanup(func() { config.Config.OFCProbeGroup = previousProbeGroup })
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
	previousFillGroups := config.Config.OFCFillGroups
	config.Config.OFCFillGroups = []config.OFCFillGroupConfig{{
		NetworkGroup: target.NetworkGroup,
		Owners:       []string{"n60", "n30", "n51", "n71", model.OpenFlareComputeNodeType},
	}}
	t.Cleanup(func() { config.Config.OFCFillGroups = previousFillGroups })
	fillOwners, err := describeOFCFillOwners(ctx, target)
	require.NoError(t, err)
	require.JSONEq(t, `["n30","n60"]`, fillOwners[ofcFillOwnersKey].InlineJSON)
	neighbor, err := repository.GetOpenFlareNodeByNodeID(ctx, "n30")
	require.NoError(t, err)
	otherView, err := describeOFCFillOwners(ctx, neighbor)
	require.NoError(t, err)
	require.Equal(t, fillOwners[ofcFillOwnersKey].SHA256, otherView[ofcFillOwnersKey].SHA256)
	neighbor.NetworkGroup = "other-group"
	otherView, err = describeOFCFillOwners(ctx, neighbor)
	require.NoError(t, err)
	require.Empty(t, otherView)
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
	previousGroup := config.Config.OFCTwoHopGroup
	config.Config.OFCTwoHopGroup = target.NetworkGroup
	t.Cleanup(func() { config.Config.OFCTwoHopGroup = previousGroup })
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
}

func TestOFCAdaptiveTopologyHandover(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	controlStore := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: controlStore.Addr()})
	previousRedis := db.Redis
	db.Redis = client
	previousGroup, previousMode := config.Config.OFCProbeGroup, config.Config.OFCAdaptiveTopology
	previousTwoHop := config.Config.OFCTwoHopGroup
	config.Config.OFCProbeGroup, config.Config.OFCAdaptiveTopology = "adaptive", true
	config.Config.OFCTwoHopGroup = "adaptive"
	t.Cleanup(func() {
		db.Redis = previousRedis
		config.Config.OFCProbeGroup, config.Config.OFCAdaptiveTopology = previousGroup, previousMode
		config.Config.OFCTwoHopGroup = previousTwoHop
		require.NoError(t, client.Close())
	})

	ctx, now := t.Context(), time.Now()
	nodes := make([]model.OpenFlareNode, 11)
	reports := make([][]protocol.OFCLinkObservation, len(nodes))
	for i := range nodes {
		nodes[i] = model.OpenFlareNode{
			NodeID: fmt.Sprintf("n%02d", i), IP: "8.8.8.8", IPManualOverride: true, Engine: enginePingora,
			NodeType: nodeTypeEdge, NetworkGroup: "adaptive", LastSeenAt: &now, OFCPeerPort: 9443,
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

	previousThreeHop := config.Config.OFCThreeHopGroup
	config.Config.OFCThreeHopGroup = "adaptive"
	t.Cleanup(func() { config.Config.OFCThreeHopGroup = previousThreeHop })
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

func TestOFCBackboneRequiresMutualAuthorizationAndReports(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	previousLinks, previousOwners := config.Config.OFCBackboneLinks, config.Config.OFCFillGroups
	t.Cleanup(func() { config.Config.OFCBackboneLinks, config.Config.OFCFillGroups = previousLinks, previousOwners })
	const capabilities = `["ofc-backbone.v1","three-hop.v1"]`
	now := time.Now()
	nodes := []model.OpenFlareNode{
		{NodeID: "a", NetworkGroup: "us-east"}, {NodeID: "b", NetworkGroup: "us-east"},
		{NodeID: "c", NetworkGroup: "us-central"}, {NodeID: "d", NetworkGroup: "us-central"},
	}
	observations := func(peers ...protocol.OFCLinkObservation) string {
		body, err := json.Marshal(peers)
		require.NoError(t, err)
		return string(body)
	}
	sample := func(peer string, session int, backbone bool) protocol.OFCLinkObservation {
		return protocol.OFCLinkObservation{NodeID: peer, ConnectionID: fmt.Sprintf("%032x", session), RTTMicros: 2200, Backbone: backbone}
	}
	reports := []string{
		observations(sample("b", 1, false)), observations(sample("a", 1, false), sample("c", 2, true)),
		observations(sample("d", 3, false), sample("b", 2, true)), observations(sample("c", 3, false)),
	}
	ctx := t.Context()
	for i := range nodes {
		node := &nodes[i]
		node.IP, node.IPManualOverride, node.Engine, node.NodeType = "8.8.8.8", true, enginePingora, nodeTypeEdge
		node.LastSeenAt, node.OFCPeerPort, node.OFCPeerLinksAt = &now, 9443, &now
		node.CapabilitiesJSON, node.OFCPeerCertificate, node.OFCPeerLinksJSON = capabilities, "cert-"+node.NodeID, reports[i]
		require.NoError(t, repository.CreateOpenFlareNode(ctx, node))
	}
	config.Config.OFCBackboneLinks = []config.OFCBackboneLink{{
		Left:  config.OFCBackboneEndpoint{NodeID: "b", NetworkGroup: "us-east"},
		Right: config.OFCBackboneEndpoint{NodeID: "c", NetworkGroup: "us-central"},
	}}
	config.Config.OFCFillGroups = []config.OFCFillGroupConfig{{NetworkGroup: "us-central", Owners: []string{"d", "not-reachable"}}}
	for i, target := range []string{"", "c", "b", ""} {
		resources, err := describeOFCBackbone(ctx, &nodes[i])
		require.NoError(t, err)
		if target == "" {
			require.Empty(t, resources)
			continue
		}
		var neighbor protocol.OFCNeighbor
		require.NoError(t, json.Unmarshal([]byte(resources[ofcBackboneKey].InlineJSON), &neighbor))
		require.Equal(t, target, neighbor.NodeID)
	}
	for _, node := range nodes {
		resources, err := describeOFCGraph(ctx, &node)
		require.NoError(t, err)
		resource := resources[ofcGraphKey]
		require.Equal(t, ofcBackboneRevision, resource.Revision)
		var graph protocol.OFCBackboneGraph
		require.NoError(t, json.Unmarshal([]byte(resource.InlineJSON), &graph))
		require.True(t, slices.ContainsFunc(graph.Edges, func(edge protocol.OFCGraphEdge) bool {
			return edge.Backbone && edge.BackboneRoute && edge.ConnectionID == sample("c", 2, true).ConnectionID
		}))
		for _, pair := range []ofcPair{{"a", "b"}, {"c", "d"}} {
			require.True(t, slices.ContainsFunc(graph.Edges, func(edge protocol.OFCGraphEdge) bool {
				return edge.A == pair.A && edge.B == pair.B && edge.BackboneRoute
			}), "all route hops must be available at %s", node.NodeID)
		}
		if node.NodeID == "a" {
			require.Equal(t, []string{"d"}, graph.Sources)
		}
	}

	nodes[2].OFCPeerLinksJSON = observations(sample("d", 3, false), sample("b", 4, true))
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &nodes[2], "ofc_peer_links_json"))
	resources, err := describeOFCGraph(ctx, &nodes[0])
	require.NoError(t, err)
	require.NotEqual(t, ofcBackboneRevision, resources[ofcGraphKey].Revision)
	require.NoError(t, repository.UpdateOpenFlareNodeColumns(ctx, &nodes[2], map[string]any{"node_type": "relay"}))
	resources, err = describeOFCBackbone(ctx, &nodes[1])
	require.NoError(t, err)
	require.Empty(t, resources, "configured relays must not be admitted as OFC backbone peers")
}

func TestOFCHTTPDirectoryIsScopedToPublicEdgeGroup(t *testing.T) {
	previous := config.Config.OFCHTTPGroups
	t.Cleanup(func() { config.Config.OFCHTTPGroups = previous })
	config.Config.OFCHTTPGroups = []config.OFCHTTPGroupConfig{
		{NetworkGroup: "east", RouteIDs: []uint64{42, 3, 42}, Generation: 2},
	}
	node := model.OpenFlareNode{
		NodeType: nodeTypeEdge, Engine: enginePingora, NetworkGroup: "east",
		IP: "8.8.8.8", IPManualOverride: true, OFCPeerPort: 9443,
	}
	resources, err := describeOFCHTTP(t.Context(), &node)
	require.NoError(t, err)
	require.JSONEq(t, `{"group":"east","routes":[3,42],"generation":2}`, resources[ofcHTTPKey].InlineJSON)
	other := node
	other.NetworkGroup = "west"
	resources, err = describeOFCHTTP(t.Context(), &other)
	require.NoError(t, err)
	require.Empty(t, resources)
	other = node
	other.NodeType = "relay"
	resources, err = describeOFCHTTP(t.Context(), &other)
	require.NoError(t, err)
	require.Empty(t, resources)
	config.Config.OFCHTTPGroups[0].Generation = 0
	_, err = describeOFCHTTP(t.Context(), &node)
	require.Error(t, err)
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
