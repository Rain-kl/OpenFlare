// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTunnelTestDB(t *testing.T) (context.Context, *gorm.DB) {
	t.Helper()
	gdb, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)
	require.NoError(t, gdb.AutoMigrate(
		&fixtures.Tunnel{},
		&fixtures.TunnelConnector{},
		&fixtures.TunnelAttachment{},
		&fixtures.TunnelService{},
		&fixtures.Zone{},
		&fixtures.ZoneDomain{},
		&fixtures.ProxyRoute{},
		&fixtures.OpenFlareNode{},
		&fixtures.OpenFlareNodeTag{},
		&fixtures.OpenFlareNodeTagBinding{},
		&fixtures.ComputeEdgeAttachment{},
	))
	ctx := context.Background()

	return ctx, gdb
}

func TestEdgeIngressCandidatesAndVerifiedRoutes(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, db *gorm.DB) {
		testEdgeIngressCandidatesAndVerifiedRoutes(t, db)
	})
}

func testEdgeIngressCandidatesAndVerifiedRoutes(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	region := fixtures.OpenFlareNodeTag{OwnerUserID: 1, Kind: cpnode.NodeTagRegion, Name: "West", Slug: "west"}
	require.NoError(t, db.Create(&region).Error)
	newEdge := func(id string, owner uint64, livePort uint16) cpnode.OpenFlareNode {
		node := cpnode.OpenFlareNode{
			NodeID: id, Name: id, OwnerUserID: owner, Engine: "pingora", IP: "198.51.100.7",
			NodeType: "edge_node", TunnelIngressPort: 19944, TunnelIngressLivePort: livePort,
			AccessToken: "test-node-token-" + id, CapabilitiesJSON: `["tunnel-ingress-v1"]`, LastSeenAt: &now,
		}
		require.NoError(t, cpnode.CreateNode(ctx, &node))
		return node
	}
	west := newEdge("west-edge", 1, 19944)
	other := newEdge("other-region", 1, 19944)
	foreign := newEdge("foreign-edge", 2, 19944)
	newEdge("configured-only", 1, 0)
	require.NoError(t, db.Create(&fixtures.OpenFlareNodeTagBinding{NodeID: west.NodeID, TagID: region.ID}).Error)

	created, err := CreateTunnel(ctx, TunnelInput{Name: "edge tunnel", ownerID: 1, RegionID: &region.ID})
	require.NoError(t, err)
	tun, err := AuthenticateTunnelToken(ctx, created.AccessToken)
	require.NoError(t, err)
	config, err := GetConnectorConfig(ctx, tun, "edge-connector", true)
	require.NoError(t, err)
	require.True(t, config.EdgeIngress)
	require.Len(t, config.CandidateRelays, 1)
	candidate := config.CandidateRelays[0]
	require.Equal(t, west.NodeID, candidate.RelayID)
	main := uint(0)
	tun.RegionID = &main
	config, err = GetConnectorConfig(ctx, tun, "edge-connector", true)
	require.NoError(t, err)
	require.Len(t, config.CandidateRelays, 2)
	tun.RegionID = &region.ID

	req := protocol.TunnelNegotiateAttachmentsRequest{
		ConnectorID: "edge-connector", Capabilities: []string{protocol.TunnelIngressCapability},
		Desired: []protocol.TunnelDesiredAttachment{{RelayID: edgeTunnelTargetBase + foreign.ID, Transport: "noise"}},
	}
	_, err = NegotiateConnectorAttachments(ctx, tun, req, "198.51.100.19")
	require.Error(t, err)
	req.Desired[0].RelayID = candidate.ID
	granted, err := NegotiateConnectorAttachments(ctx, tun, req, "198.51.100.19")
	require.NoError(t, err)
	require.Len(t, granted.Attachments, 1)
	grant := granted.Attachments[0]
	ingress, err := DescribeEdgeTunnelIngress(ctx, &west)
	require.NoError(t, err)
	require.Len(t, ingress.Services, 1)
	require.Equal(t, grant.SessionToken, ingress.Services[0].Token)
	require.Equal(t, candidate.NoisePublicKey, ingress.NoisePublicKey)
	_, err = CreateTunnelService(ctx, tun.ID, TunnelServiceInput{
		Name: "foreign TCP", ServiceType: "tcp", EdgeNodeID: foreign.ID, ListenPort: 22332, TargetAddr: "127.0.0.1:22",
	})
	require.Error(t, err)
	l4, err := CreateTunnelService(ctx, tun.ID, TunnelServiceInput{
		Name: "regional TCP", ServiceType: "tcp", EdgeNodeID: west.ID, ListenPort: 22332, TargetAddr: "127.0.0.1:22",
	})
	require.NoError(t, err)
	ingress, err = DescribeEdgeTunnelIngress(ctx, &west)
	require.NoError(t, err)
	require.Len(t, ingress.Services, 2)
	require.Equal(t, l4.ListenPort, ingress.Services[1].ListenPort)
	require.Equal(t, "tcp", ingress.Services[1].ServiceType)
	config, err = GetConnectorConfig(ctx, tun, req.ConnectorID, true)
	require.NoError(t, err)
	require.Len(t, config.Services, 1)
	require.Equal(t, candidate.ID, config.Services[0].RelayID)
	require.Equal(t, l4.TargetAddr, config.Services[0].TargetAddr)
	before, err := publication.BuildTunnelRoutingSnapshot(ctx, other.OwnerUserID, other.ID, other.HasCapability(protocol.TunnelIngressCapability))
	require.NoError(t, err)
	require.Empty(t, before.Tunnels[0].Relays)
	report := &protocol.TunnelIngressReport{Port: 19944, VerifiedAttachments: []protocol.RelayVerifiedAttachment{{
		ConnectorID: req.ConnectorID, ServiceName: grant.ServiceName, RTTMs: 20,
	}}}
	changed, err := VerifyEdgeTunnelReport(ctx, &west, report, time.Now().UTC())
	require.NoError(t, err)
	require.True(t, changed)
	after, err := publication.BuildTunnelRoutingSnapshot(ctx, other.OwnerUserID, other.ID, other.HasCapability(protocol.TunnelIngressCapability))
	require.NoError(t, err)
	require.Len(t, after.Tunnels[0].Relays, 1)
	require.Equal(t, west.NodeID, after.Tunnels[0].Relays[0].MeshTarget)
	require.False(t, after.Tunnels[0].Relays[0].IsColocated)
	require.Equal(t, candidate.ID, after.Tunnels[0].Relays[0].RelayID)
	require.Equal(t, protocol.TunnelContractVersion, after.SchemaVersion)
	require.Equal(t, before.GeneratedAtUnix, after.GeneratedAtUnix)
	withoutIngress, err := publication.BuildTunnelRoutingSnapshot(ctx, other.OwnerUserID, other.ID, false)
	require.NoError(t, err)
	require.Len(t, withoutIngress.Tunnels, 1)
	require.Nil(t, withoutIngress.Tunnels[0].Relays)
	renewed, err := NegotiateConnectorAttachments(ctx, tun, req, "198.51.100.19")
	require.NoError(t, err)
	require.Equal(t, grant.SessionToken, renewed.Attachments[0].SessionToken)
	require.Equal(t, cptunnel.TunnelAttachmentStateActive, renewed.Attachments[0].State)
	detail, err := GetTunnelDetail(ctx, tun.ID)
	require.NoError(t, err)
	require.Equal(t, []TunnelIngressEdgeView{{ID: west.ID, Name: west.Name, Address: west.IP, Port: 19944}}, detail.IngressEdges)
	foreignRoutes, err := publication.BuildTunnelRoutingSnapshot(ctx, foreign.OwnerUserID, foreign.ID, foreign.HasCapability(protocol.TunnelIngressCapability))
	require.NoError(t, err)
	require.Empty(t, foreignRoutes.Tunnels)
}

func TestL4ServiceEdgeValidationAndPortConflicts(t *testing.T) {
	ctx, db := setupTunnelTestDB(t)
	now := time.Now().UTC()
	region := fixtures.OpenFlareNodeTag{OwnerUserID: 1, Kind: cpnode.NodeTagRegion, Name: "East", Slug: "east"}
	require.NoError(t, db.Create(&region).Error)

	mkEdge := func(id, ip string, ingress, live, ofc uint16, seen time.Time) cpnode.OpenFlareNode {
		node := cpnode.OpenFlareNode{
			NodeID: id, Name: id, OwnerUserID: 1, Engine: "pingora", IP: ip,
			NodeType: "edge_node", TunnelIngressPort: ingress, TunnelIngressLivePort: live,
			OFCPeerListenPort: ofc, AccessToken: "tok-" + id,
			CapabilitiesJSON: `["tunnel-ingress-v1"]`, LastSeenAt: &seen,
		}
		require.NoError(t, cpnode.CreateNode(ctx, &node))
		require.NoError(t, db.Create(&fixtures.OpenFlareNodeTagBinding{NodeID: node.NodeID, TagID: region.ID}).Error)
		return node
	}

	ready := mkEdge("edge-ready", "198.51.100.11", 7443, 7443, 7444, now)
	badIP := mkEdge("edge-bad-ip", "0.0.0.0", 7443, 7443, 7444, now)
	notLive := mkEdge("edge-not-live", "198.51.100.12", 7443, 0, 7444, now)
	stale := mkEdge("edge-stale", "198.51.100.13", 7443, 7443, 7444, now.Add(-5*time.Minute))

	created, err := CreateTunnel(ctx, TunnelInput{Name: "l4-check-1", ownerID: 1, RegionID: &region.ID})
	require.NoError(t, err)
	second, err := CreateTunnel(ctx, TunnelInput{Name: "l4-check-2", ownerID: 1, RegionID: &region.ID})
	require.NoError(t, err)

	_, err = CreateTunnelService(ctx, created.Tunnel.ID, TunnelServiceInput{
		Name: "bad-ip", ServiceType: "tcp", EdgeNodeID: badIP.ID, ListenPort: 2201, TargetAddr: "127.0.0.1:22",
	})
	require.ErrorContains(t, err, errTunnelEdgeAddressInvalid)

	_, err = CreateTunnelService(ctx, created.Tunnel.ID, TunnelServiceInput{
		Name: "not-live", ServiceType: "tcp", EdgeNodeID: notLive.ID, ListenPort: 2202, TargetAddr: "127.0.0.1:22",
	})
	require.ErrorContains(t, err, errTunnelEdgeNotListening)

	_, err = CreateTunnelService(ctx, created.Tunnel.ID, TunnelServiceInput{
		Name: "stale", ServiceType: "tcp", EdgeNodeID: stale.ID, ListenPort: 2203, TargetAddr: "127.0.0.1:22",
	})
	require.ErrorContains(t, err, errTunnelEdgeNotListening)

	_, err = CreateTunnelService(ctx, created.Tunnel.ID, TunnelServiceInput{
		Name: "ingress-conflict", ServiceType: "tcp", EdgeNodeID: ready.ID, ListenPort: 7443, TargetAddr: "127.0.0.1:22",
	})
	require.ErrorContains(t, err, errTunnelServicePortInUse)

	_, err = CreateTunnelService(ctx, created.Tunnel.ID, TunnelServiceInput{
		Name: "ofc-udp-conflict", ServiceType: "udp", EdgeNodeID: ready.ID, ListenPort: 7444, TargetAddr: "127.0.0.1:5353",
	})
	require.ErrorContains(t, err, errTunnelServicePortInUse)

	svc1, err := CreateTunnelService(ctx, created.Tunnel.ID, TunnelServiceInput{
		Name: "ssh-1", ServiceType: "tcp", EdgeNodeID: ready.ID, ListenPort: 2222, TargetAddr: "127.0.0.1:22",
	})
	require.NoError(t, err)

	// Same edge + protocol + port across tunnels must conflict instead of silently skipping.
	_, err = CreateTunnelService(ctx, second.Tunnel.ID, TunnelServiceInput{
		Name: "ssh-2", ServiceType: "tcp", EdgeNodeID: ready.ID, ListenPort: 2222, TargetAddr: "127.0.0.1:222",
	})
	require.ErrorContains(t, err, errTunnelServicePortInUse)

	// Floating regional service colliding with an Edge-bound service port must conflict.
	_, err = CreateTunnelService(ctx, second.Tunnel.ID, TunnelServiceInput{
		Name: "floating-conflict", ServiceType: "tcp", ListenPort: 2222, TargetAddr: "127.0.0.1:222",
	})
	require.ErrorContains(t, err, errTunnelServicePortInUse)

	// Updating the same service without changing its port succeeds.
	_, err = UpdateTunnelService(ctx, created.Tunnel.ID, svc1.ID, TunnelServiceInput{
		Name: "ssh-1-renamed", ServiceType: "tcp", EdgeNodeID: ready.ID, ListenPort: 2222, TargetAddr: "127.0.0.1:22",
	})
	require.NoError(t, err)

	// Changing regions rejects an assigned Edge until its listener is ready.
	primary, err := CreateTunnel(ctx, TunnelInput{Name: "change-region", ownerID: 1})
	require.NoError(t, err)
	pinnedEdge := mkEdge("edge-cutover", "198.51.100.14", 7443, 7443, 7444, now)
	pinnedSvc, err := CreateTunnelService(ctx, primary.Tunnel.ID, TunnelServiceInput{
		Name: "pinned-tcp", ServiceType: "tcp", EdgeNodeID: pinnedEdge.ID, ListenPort: 2300, TargetAddr: "127.0.0.1:23",
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&fixtures.OpenFlareNode{}).Where("id = ?", pinnedEdge.ID).Update("tunnel_ingress_live_port", 0).Error)
	_, err = UpdateTunnel(ctx, primary.Tunnel.ID, TunnelInput{Name: "change-region", ownerID: 1, RegionID: &region.ID})
	require.ErrorContains(t, err, errTunnelEdgeNotListening)

	require.NoError(t, db.Model(&fixtures.OpenFlareNode{}).Where("id = ?", pinnedEdge.ID).Update("tunnel_ingress_live_port", 7443).Error)
	_, err = UpdateTunnel(ctx, primary.Tunnel.ID, TunnelInput{Name: "change-region", ownerID: 1, RegionID: &region.ID})
	require.NoError(t, err)
	assert.Equal(t, pinnedEdge.ID, pinnedSvc.EdgeNodeID)

	// Overlapping vs disjoint regions for floating L4 ports: same-owner disjoint regions may reuse ports,
	// while regions sharing an Edge reject duplicate floating (protocol, port).
	west := fixtures.OpenFlareNodeTag{OwnerUserID: 1, Kind: cpnode.NodeTagRegion, Name: "West", Slug: "west"}
	south := fixtures.OpenFlareNodeTag{OwnerUserID: 1, Kind: cpnode.NodeTagRegion, Name: "South", Slug: "south"}
	require.NoError(t, db.Create(&west).Error)
	require.NoError(t, db.Create(&south).Error)
	require.NoError(t, db.Create(&fixtures.OpenFlareNodeTagBinding{NodeID: ready.NodeID, TagID: west.ID}).Error)
	southOnly := fixtures.OpenFlareNode{
		NodeID: "edge-south", Name: "edge-south", OwnerUserID: 1, Engine: "pingora", IP: "198.51.100.15",
		NodeType: "edge_node", TunnelIngressPort: 7443, TunnelIngressLivePort: 7443,
		AccessToken: "tok-south", CapabilitiesJSON: `["tunnel-ingress-v1"]`, LastSeenAt: &now,
	}
	require.NoError(t, db.Create(&southOnly).Error)
	require.NoError(t, db.Create(&fixtures.OpenFlareNodeTagBinding{NodeID: southOnly.NodeID, TagID: south.ID}).Error)

	westTun, err := CreateTunnel(ctx, TunnelInput{Name: "l4-west", ownerID: 1, RegionID: &west.ID})
	require.NoError(t, err)
	southTun, err := CreateTunnel(ctx, TunnelInput{Name: "l4-south", ownerID: 1, RegionID: &south.ID})
	require.NoError(t, err)
	_, err = CreateTunnelService(ctx, created.Tunnel.ID, TunnelServiceInput{
		Name: "float-east", ServiceType: "tcp", ListenPort: 3100, TargetAddr: "127.0.0.1:3100",
	})
	require.NoError(t, err)
	_, err = CreateTunnelService(ctx, westTun.Tunnel.ID, TunnelServiceInput{
		Name: "float-west-overlap", ServiceType: "tcp", ListenPort: 3100, TargetAddr: "127.0.0.1:3100",
	})
	require.ErrorContains(t, err, errTunnelServicePortInUse)
	_, err = CreateTunnelService(ctx, southTun.Tunnel.ID, TunnelServiceInput{
		Name: "float-south-disjoint", ServiceType: "tcp", ListenPort: 3100, TargetAddr: "127.0.0.1:3100",
	})
	require.NoError(t, err)
}

func TestTunnelBootstrapCodec(t *testing.T) {
	wrapped, err := EncodeBootstrapToken("https://ctrl.example.com/", bootstrapKindTunnel, "tun_abc123")
	require.NoError(t, err)
	assert.Contains(t, wrapped, "oftok1_")

	decoded, err := DecodeBootstrapToken(wrapped)
	require.NoError(t, err)
	assert.Equal(t, 1, decoded.Version)
	assert.Equal(t, "https://ctrl.example.com", decoded.ServerURL)
	assert.Equal(t, bootstrapKindTunnel, decoded.Kind)
	assert.Equal(t, "tun_abc123", decoded.Token)
	assert.Equal(t, "tun_abc123", ExtractRawToken(wrapped, bootstrapKindTunnel))
	assert.Equal(t, "raw_secret", ExtractRawToken("raw_secret", bootstrapKindTunnel))
}

func TestGetLatestTunnelReleaseFiltering(t *testing.T) {
	ctx, _ := setupTunnelTestDB(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `[
			{"tag_name":"edge-v9.9.9","name":"Edge Release","prerelease":false,"draft":false},
			{"tag_name":"tunnel-v0.3.0-rc.1","name":"Tunnel RC","prerelease":true,"draft":false},
			{"tag_name":"tunnel-v0.2.1","name":"Tunnel 0.2.1","prerelease":false,"draft":false},
			{"tag_name":"tunnel-v0.1.0","name":"Tunnel 0.1.0","prerelease":false,"draft":false}
		]`)
	}))
	defer srv.Close()

	oldFn := releaseHTTPClientFn
	releaseHTTPClientFn = func() *http.Client { return srv.Client() }
	defer func() { releaseHTTPClientFn = oldFn }()

	// Intercept GitHub endpoint by pointing githubReleasesEndpointTemplate? Instead use RoundTripper on srv.Client.
	client := &http.Client{
		Timeout: time.Second,
		Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = srv.Listener.Addr().String()
			return http.DefaultTransport.RoundTrip(cloned)
		}),
	}
	releaseHTTPClientFn = func() *http.Client { return client }

	stable, err := GetLatestTunnelRelease(ctx, "stable")
	require.NoError(t, err)
	assert.Equal(t, "tunnel-v0.2.1", stable.TagName)

	preview, err := GetLatestTunnelRelease(ctx, "preview")
	require.NoError(t, err)
	assert.Equal(t, "tunnel-v0.3.0-rc.1", preview.TagName)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestDescribeEdgeTunnelIngressIncludesComputeCallKey(t *testing.T) {
	ctx, _ := setupTunnelTestDB(t)
	now := time.Now().UTC()
	edgeCaps := fmt.Sprintf("[%q,%q]", protocol.TunnelIngressCapability, protocol.ComputeEdgeIngressCapability)
	computeCap := fmt.Sprintf("[%q]", protocol.ComputeEdgeIngressCapability)

	edge := cpnode.OpenFlareNode{
		NodeID: "ingress-edge", NodeType: "edge_node", Engine: "pingora", OwnerUserID: 42,
		AccessToken: "ingress-fixture", IP: "192.0.2.10", TunnelIngressPort: 7443, TunnelIngressLivePort: 7443,
		LastSeenAt: &now, CapabilitiesJSON: edgeCaps,
	}
	executor := cpnode.OpenFlareNode{
		NodeID: "compute-exec", NodeType: cpnode.OpenFlareComputeNodeType, Engine: "pingora", OwnerUserID: 42,
		AccessToken: "compute-fixture", LastSeenAt: &now, CapabilitiesJSON: computeCap,
	}
	require.NoError(t, cpnode.CreateNode(ctx, &edge))
	require.NoError(t, cpnode.CreateNode(ctx, &executor))

	grants, err := cpcompute.NegotiateRelays(ctx, cpcompute.ExecutorContext{
		ID: executor.ID, NodeID: executor.NodeID, OwnerUserID: executor.OwnerUserID,
		NodeType: executor.NodeType, Engine: executor.Engine, AccessToken: executor.AccessToken,
		HasComputeEdgeIngress: true,
	}, protocol.ComputeRelayNegotiateRequest{
		Desired: []protocol.TunnelDesiredAttachment{{RelayID: protocol.EdgeAttachmentTargetBase + edge.ID, RTTMs: 9}},
	}, 0)
	require.NoError(t, err)
	require.Len(t, grants.Attachments, 1)
	grant := grants.Attachments[0]

	cfg, err := DescribeEdgeTunnelIngress(ctx, &edge)
	require.NoError(t, err)
	require.Len(t, cfg.Services, 1)
	require.Equal(t, grant.Token, cfg.Services[0].Token)
	require.Equal(t, protocol.DirectComputePublicKey(executor.AccessToken), cfg.Services[0].ComputeCallKey)

	changed, err := VerifyEdgeTunnelReport(ctx, &edge, &protocol.TunnelIngressReport{
		Port: edge.TunnelIngressPort, ComputeSupported: true,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{{ServiceName: grant.ServiceName, RTTMs: 9}},
	}, now)
	require.NoError(t, err)
	require.True(t, changed)
}

func TestEdgeCandidatesPropagateProbeCapability(t *testing.T) {
	ctx, gdb := setupTunnelTestDB(t)
	now := time.Now().UTC()
	regionAll := uint(0)
	tun := fixtures.Tunnel{
		OwnerUserID: 42, RegionID: &regionAll, TunnelID: "probe-cap-tun", Name: "probe cap",
		AccessToken: "probe-cap-secret", Enabled: true, HARelayCount: 1,
	}
	require.NoError(t, gdb.Create(&tun).Error)

	newEdge := cpnode.OpenFlareNode{
		NodeID: "edge-probe-v1", NodeType: "edge_node", Engine: "pingora", OwnerUserID: 42,
		AccessToken: "edge-new-token", IP: "192.0.2.30", TunnelIngressPort: 19944, TunnelIngressLivePort: 19944,
		LastSeenAt: &now,
		CapabilitiesJSON: fmt.Sprintf("[%q,%q,%q]",
			protocol.TunnelIngressCapability,
			protocol.ComputeEdgeIngressCapability,
			protocol.TunnelIngressProbeCapability),
	}
	oldEdge := cpnode.OpenFlareNode{
		NodeID: "edge-legacy", NodeType: "edge_node", Engine: "pingora", OwnerUserID: 42,
		AccessToken: "edge-old-token", IP: "192.0.2.31", TunnelIngressPort: 19944, TunnelIngressLivePort: 19944,
		LastSeenAt: &now,
		CapabilitiesJSON: fmt.Sprintf("[%q,%q]",
			protocol.TunnelIngressCapability,
			protocol.ComputeEdgeIngressCapability),
	}
	require.NoError(t, cpnode.CreateNode(ctx, &newEdge))
	require.NoError(t, cpnode.CreateNode(ctx, &oldEdge))

	tunnelCandidates, err := connectorEdgeCandidates(ctx, &cptunnel.Tunnel{
		ID: tun.ID, OwnerUserID: tun.OwnerUserID, RegionID: tun.RegionID,
	}, now)
	require.NoError(t, err)
	byID := map[string]bool{}
	for _, c := range tunnelCandidates {
		byID[c.RelayID] = c.ProbeSupported
	}
	require.Equal(t, map[string]bool{"edge-probe-v1": true, "edge-legacy": false}, byID)

	computeCandidates, err := cpnode.ListComputeEdgeIngressCandidates(ctx, 42, now)
	require.NoError(t, err)
	computeByID := map[string]bool{}
	for _, c := range computeCandidates {
		computeByID[c.RelayID] = c.ProbeSupported
	}
	require.Equal(t, map[string]bool{"edge-probe-v1": true, "edge-legacy": false}, computeByID)
}

func TestVerifyEdgeTunnelReportNormalizesNonUTCTimestamp(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, gdb *gorm.DB) {
		ctx := context.Background()
		loc := time.FixedZone("UTC+8", 8*3600)
		localNow := time.Now().In(loc)
		utcNow := localNow.UTC()
		leaseExpiry := utcNow.Add(60 * time.Second)

		edge := cpnode.OpenFlareNode{
			NodeID: "tz-edge", NodeType: "edge_node", Engine: "pingora", OwnerUserID: 42,
			AccessToken: "tz-edge-secret", IP: "192.0.2.20",
			TunnelIngressPort: 19944, TunnelIngressLivePort: 19944, LastSeenAt: &utcNow,
			CapabilitiesJSON: fmt.Sprintf("[%q]", protocol.TunnelIngressCapability),
		}
		require.NoError(t, cpnode.CreateNode(ctx, &edge))

		regionAll := uint(0)
		tun := fixtures.Tunnel{
			OwnerUserID: 42, RegionID: &regionAll, TunnelID: "tz-tunnel", Name: "tz tunnel",
			AccessToken: "tz-tun-secret", Enabled: true, HARelayCount: 1,
		}
		require.NoError(t, gdb.Create(&tun).Error)

		att := fixtures.TunnelAttachment{
			TunnelID: tun.ID, ConnectorID: "tz-connector", EdgeNodeID: edge.ID,
			ServiceName: "http_t_tz_service", SessionToken: "ses_tz",
			Transport: cptunnel.TunnelTransportNoise, State: cptunnel.TunnelAttachmentStateConnecting,
			LeaseExpiresAt: &leaseExpiry,
		}
		require.NoError(t, gdb.Create(&att).Error)

		changed, err := VerifyEdgeTunnelReport(ctx, &edge, &protocol.TunnelIngressReport{
			Port: edge.TunnelIngressPort,
			VerifiedAttachments: []protocol.RelayVerifiedAttachment{{
				ConnectorID: "tz-connector", ServiceName: "http_t_tz_service", RTTMs: 5,
			}},
		}, localNow)
		require.NoError(t, err)
		require.True(t, changed)

		var stored fixtures.TunnelAttachment
		require.NoError(t, gdb.First(&stored, att.ID).Error)
		require.Equal(t, cptunnel.TunnelAttachmentStateActive, stored.State)
		require.NotNil(t, stored.RelayVerifiedAt)
	})
}
