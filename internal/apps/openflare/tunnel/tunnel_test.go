// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTunnelTestDB(t *testing.T) (context.Context, *gorm.DB) {
	t.Helper()
	gdb, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)
	require.NoError(t, gdb.AutoMigrate(
		&model.TunnelRelayPool{},
		&model.TunnelRelay{},
		&model.Tunnel{},
		&model.TunnelConnector{},
		&model.TunnelAttachment{},
		&model.TunnelService{},
		&model.Zone{},
		&model.ZoneDomain{},
		&model.ProxyRoute{},
		&model.OpenFlareNode{},
		&model.OpenFlareNodeTag{},
		&model.OpenFlareNodeTagBinding{},
		&model.ComputeRelayAttachment{},
	))
	ctx := context.Background()

	pool, err := repository.GetDefaultTunnelRelayPool(ctx)
	if err != nil || pool == nil {
		require.NoError(t, repository.CreateTunnelRelayPool(ctx, &model.TunnelRelayPool{
			PoolKey:           "default",
			Name:              "Default Pool",
			IsDefault:         true,
			RoutingPolicyJSON: "{}",
		}))
	}
	return ctx, gdb
}

func TestEdgeIngressCandidatesAndVerifiedRoutes(t *testing.T) {
	ctx, db := setupTunnelTestDB(t)
	now := time.Now().UTC()
	region := model.OpenFlareNodeTag{OwnerUserID: 1, Kind: model.NodeTagRegion, Name: "West", Slug: "west"}
	require.NoError(t, db.Create(&region).Error)
	newEdge := func(id string, owner uint64, livePort uint16) model.OpenFlareNode {
		node := model.OpenFlareNode{
			NodeID: id, Name: id, OwnerUserID: owner, Engine: "pingora", IP: "198.51.100.7",
			NodeType: "edge_node", TunnelIngressPort: 19944, TunnelIngressLivePort: livePort,
			AccessToken: "test-node-token-" + id, CapabilitiesJSON: `["tunnel-ingress-v1"]`, LastSeenAt: &now,
		}
		require.NoError(t, db.Create(&node).Error)
		return node
	}
	west := newEdge("west-edge", 1, 19944)
	other := newEdge("other-region", 1, 19944)
	foreign := newEdge("foreign-edge", 2, 19944)
	newEdge("configured-only", 1, 0)
	require.NoError(t, db.Create(&model.OpenFlareNodeTagBinding{NodeID: west.NodeID, TagID: region.ID}).Error)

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
	require.Zero(t, candidate.GatewayPort)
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
	before, err := BuildEdgeTunnelRouting(ctx, &other)
	require.NoError(t, err)
	require.Empty(t, before.Tunnels[0].Relays)
	report := &protocol.TunnelIngressReport{Port: 19944, VerifiedAttachments: []protocol.RelayVerifiedAttachment{{
		ConnectorID: req.ConnectorID, ServiceName: grant.ServiceName, RTTMs: 20,
	}}}
	changed, err := VerifyEdgeTunnelReport(ctx, &west, report, time.Now().UTC())
	require.NoError(t, err)
	require.True(t, changed)
	after, err := BuildEdgeTunnelRouting(ctx, &other)
	require.NoError(t, err)
	require.Len(t, after.Tunnels[0].Relays, 1)
	require.Equal(t, west.NodeID, after.Tunnels[0].Relays[0].MeshTarget)
	require.False(t, after.Tunnels[0].Relays[0].IsColocated)
	foreignRoutes, err := BuildEdgeTunnelRouting(ctx, &foreign)
	require.NoError(t, err)
	require.Empty(t, foreignRoutes.Tunnels)
}

func TestL4ServiceEdgeValidationAndPortConflicts(t *testing.T) {
	ctx, db := setupTunnelTestDB(t)
	now := time.Now().UTC()
	region := model.OpenFlareNodeTag{OwnerUserID: 1, Kind: model.NodeTagRegion, Name: "East", Slug: "east"}
	require.NoError(t, db.Create(&region).Error)

	mkEdge := func(id, ip string, ingress, live, ofc uint16, seen time.Time) model.OpenFlareNode {
		node := model.OpenFlareNode{
			NodeID: id, Name: id, OwnerUserID: 1, Engine: "pingora", IP: ip,
			NodeType: "edge_node", TunnelIngressPort: ingress, TunnelIngressLivePort: live,
			OFCPeerListenPort: ofc, AccessToken: "tok-" + id,
			CapabilitiesJSON: `["tunnel-ingress-v1"]`, LastSeenAt: &seen,
		}
		require.NoError(t, db.Create(&node).Error)
		require.NoError(t, db.Create(&model.OpenFlareNodeTagBinding{NodeID: node.NodeID, TagID: region.ID}).Error)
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

	// Region cutover rejects unready Edge on legacy tunnel until Edge is listening.
	legacy, err := CreateTunnel(ctx, TunnelInput{Name: "legacy-cutover", ownerID: 1})
	require.NoError(t, err)
	legacyEdge := mkEdge("edge-cutover", "198.51.100.14", 7443, 7443, 7444, now)
	legacySvc, err := CreateTunnelService(ctx, legacy.Tunnel.ID, TunnelServiceInput{
		Name: "legacy-tcp", ServiceType: "tcp", EdgeNodeID: legacyEdge.ID, ListenPort: 2300, TargetAddr: "127.0.0.1:23",
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.OpenFlareNode{}).Where("id = ?", legacyEdge.ID).Update("tunnel_ingress_live_port", 0).Error)
	_, err = UpdateTunnel(ctx, legacy.Tunnel.ID, TunnelInput{Name: "legacy-cutover", ownerID: 1, RegionID: &region.ID})
	require.ErrorContains(t, err, errTunnelEdgeNotListening)

	require.NoError(t, db.Model(&model.OpenFlareNode{}).Where("id = ?", legacyEdge.ID).Update("tunnel_ingress_live_port", 7443).Error)
	_, err = UpdateTunnel(ctx, legacy.Tunnel.ID, TunnelInput{Name: "legacy-cutover", ownerID: 1, RegionID: &region.ID})
	require.NoError(t, err)
	assert.Equal(t, legacyEdge.ID, legacySvc.EdgeNodeID)

	// Overlapping vs disjoint regions for floating L4 ports: same-owner disjoint regions may reuse ports,
	// while regions sharing an Edge reject duplicate floating (protocol, port).
	west := model.OpenFlareNodeTag{OwnerUserID: 1, Kind: model.NodeTagRegion, Name: "West", Slug: "west"}
	south := model.OpenFlareNodeTag{OwnerUserID: 1, Kind: model.NodeTagRegion, Name: "South", Slug: "south"}
	require.NoError(t, db.Create(&west).Error)
	require.NoError(t, db.Create(&south).Error)
	require.NoError(t, db.Create(&model.OpenFlareNodeTagBinding{NodeID: ready.NodeID, TagID: west.ID}).Error)
	southOnly := model.OpenFlareNode{
		NodeID: "edge-south", Name: "edge-south", OwnerUserID: 1, Engine: "pingora", IP: "198.51.100.15",
		NodeType: "edge_node", TunnelIngressPort: 7443, TunnelIngressLivePort: 7443,
		AccessToken: "tok-south", CapabilitiesJSON: `["tunnel-ingress-v1"]`, LastSeenAt: &now,
	}
	require.NoError(t, db.Create(&southOnly).Error)
	require.NoError(t, db.Create(&model.OpenFlareNodeTagBinding{NodeID: southOnly.NodeID, TagID: south.ID}).Error)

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

func TestRegionalL4TakeoverParallelAndSameIPCutover(t *testing.T) {
	ctx, db := setupTunnelTestDB(t)
	now := time.Now().UTC()

	// Parallel (different IP) relay vs same-IP colocated relay.
	regParallel, err := RegisterRelay(ctx, nil, protocol.RelayRegisterRequest{
		RelayID: "relay-parallel", Name: "Relay Parallel", PublicAddr: "198.51.100.10",
		TransportPort: 7443, GatewayPort: 8443,
	}, "198.51.100.10")
	require.NoError(t, err)
	regSameIP, err := RegisterRelay(ctx, nil, protocol.RelayRegisterRequest{
		RelayID: "relay-sameip", Name: "Relay SameIP", PublicAddr: "198.51.100.30",
		TransportPort: 7443, GatewayPort: 8443, ColocatedEdgeNodeID: "edge-sameip",
	}, "198.51.100.30")
	require.NoError(t, err)

	mkEdge := func(id, ip string) model.OpenFlareNode {
		node := model.OpenFlareNode{
			NodeID: id, Name: id, OwnerUserID: 1, Engine: "pingora", IP: ip,
			NodeType: "edge_node", TunnelIngressPort: 17443, TunnelIngressLivePort: 17443,
			AccessToken: "tok-" + id, CapabilitiesJSON: `["tunnel-ingress-v1"]`, LastSeenAt: &now,
		}
		require.NoError(t, db.Create(&node).Error)
		return node
	}
	edgeParallel := mkEdge("edge-parallel", "198.51.100.20")
	edgeSameIP := mkEdge("edge-sameip", "198.51.100.30")

	tunDeploy, err := CreateTunnel(ctx, TunnelInput{Name: "takeover-tun", HARelayCount: 1})
	require.NoError(t, err)
	tunID := tunDeploy.Tunnel.ID

	svcParallel, err := CreateTunnelService(ctx, tunID, TunnelServiceInput{
		Name: "tcp-parallel", ServiceType: "tcp", RelayID: regParallel.ID, EdgeNodeID: edgeParallel.ID,
		ListenPort: 2201, TargetAddr: "10.0.0.2:22",
	})
	require.NoError(t, err)
	svcSameIP, err := CreateTunnelService(ctx, tunID, TunnelServiceInput{
		Name: "tcp-sameip", ServiceType: "tcp", RelayID: regSameIP.ID, EdgeNodeID: edgeSameIP.ID,
		ListenPort: 2202, TargetAddr: "10.0.0.3:22",
	})
	require.NoError(t, err)

	tun, err := AuthenticateTunnelToken(ctx, tunDeploy.AccessToken)
	require.NoError(t, err)
	_, err = NegotiateConnectorAttachments(ctx, tun, protocol.TunnelNegotiateAttachmentsRequest{
		ConnectorID: "conn-takeover",
		Desired: []protocol.TunnelDesiredAttachment{
			{RelayID: regParallel.ID, Transport: "noise", RTTMs: 20},
			{RelayID: regSameIP.ID, Transport: "noise", RTTMs: 25},
		},
	}, "203.0.113.1")
	require.NoError(t, err)

	mainRegion := uint(0)
	_, err = UpdateTunnel(ctx, tunID, TunnelInput{Name: "takeover-tun", ownerID: 1, RegionID: &mainRegion, HARelayCount: 1})
	require.NoError(t, err)
	tun, err = AuthenticateTunnelToken(ctx, tunDeploy.AccessToken)
	require.NoError(t, err)

	// Connector negotiates both pinned Edge targets even though HARelayCount == 1.
	negEdge, err := NegotiateConnectorAttachments(ctx, tun, protocol.TunnelNegotiateAttachmentsRequest{
		ConnectorID:  "conn-takeover",
		Capabilities: []string{protocol.TunnelIngressCapability},
		Desired: []protocol.TunnelDesiredAttachment{
			{RelayID: edgeTunnelTargetBase + edgeParallel.ID, Transport: "noise", RTTMs: 15},
			{RelayID: edgeTunnelTargetBase + edgeSameIP.ID, Transport: "noise", RTTMs: 30},
		},
	}, "203.0.113.1")
	require.NoError(t, err)
	require.Len(t, negEdge.Attachments, 2)

	// Before Edge attachments are verified, BOTH old relays must continue serving their L4 ports.
	rParallel, err := AuthenticateRelayToken(ctx, regParallel.AccessToken)
	require.NoError(t, err)
	rSameIP, err := AuthenticateRelayToken(ctx, regSameIP.AccessToken)
	require.NoError(t, err)

	l4Ports := func(services []protocol.RelayServiceSpec) []int {
		var ports []int
		for _, svc := range services {
			if svc.ServiceType == "tcp" || svc.ServiceType == "udp" {
				ports = append(ports, svc.ListenPort)
			}
		}
		return ports
	}

	rParallelCfg, err := GetRelayRuntimeConfig(ctx, rParallel, false)
	require.NoError(t, err)
	require.Equal(t, []int{svcParallel.ListenPort}, l4Ports(rParallelCfg.Services))

	rSameIPCfgBefore, err := GetRelayRuntimeConfig(ctx, rSameIP, false)
	require.NoError(t, err)
	require.Equal(t, []int{svcSameIP.ListenPort}, l4Ports(rSameIPCfgBefore.Services))

	// Connector config keeps both legacy relays and emits both Edge & legacy L4 rules.
	connCfg, err := GetConnectorConfig(ctx, tun, "conn-takeover", true)
	require.NoError(t, err)
	require.Len(t, connCfg.Services, 4)

	// Verify both Edges via heartbeat proof.
	_, err = VerifyEdgeTunnelReport(ctx, &edgeParallel, &protocol.TunnelIngressReport{
		Port: 17443,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{{
			ConnectorID: "conn-takeover", ServiceName: negEdge.Attachments[0].ServiceName, RTTMs: 15,
		}},
	}, time.Now().UTC())
	require.NoError(t, err)
	_, err = VerifyEdgeTunnelReport(ctx, &edgeSameIP, &protocol.TunnelIngressReport{
		Port: 17443,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{{
			ConnectorID: "conn-takeover", ServiceName: negEdge.Attachments[1].ServiceName, RTTMs: 30,
		}},
	}, time.Now().UTC())
	require.NoError(t, err)

	// HTTP attachment proof alone does not withdraw legacy relay L4 listeners; operator clears relay_id explicitly.
	rSameIPCfgAfter, err := GetRelayRuntimeConfig(ctx, rSameIP, false)
	require.NoError(t, err)
	require.Equal(t, []int{svcSameIP.ListenPort}, l4Ports(rSameIPCfgAfter.Services))

	rParallelCfgAfterVerify, err := GetRelayRuntimeConfig(ctx, rParallel, false)
	require.NoError(t, err)
	require.Equal(t, []int{svcParallel.ListenPort}, l4Ports(rParallelCfgAfterVerify.Services))

	for _, svc := range []struct {
		id, edgeID uint
		name, addr string
		port       int
	}{
		{svcParallel.ID, edgeParallel.ID, svcParallel.Name, svcParallel.TargetAddr, svcParallel.ListenPort},
		{svcSameIP.ID, edgeSameIP.ID, svcSameIP.Name, svcSameIP.TargetAddr, svcSameIP.ListenPort},
	} {
		_, err = UpdateTunnelService(ctx, tunID, svc.id, TunnelServiceInput{
			Name: svc.name, ServiceType: "tcp", RelayID: 0, EdgeNodeID: svc.edgeID,
			ListenPort: svc.port, TargetAddr: svc.addr,
		})
		require.NoError(t, err)
	}
	rParallelCfgFinal, err := GetRelayRuntimeConfig(ctx, rParallel, false)
	require.NoError(t, err)
	require.Empty(t, l4Ports(rParallelCfgFinal.Services))
	rSameIPCfgFinal, err := GetRelayRuntimeConfig(ctx, rSameIP, false)
	require.NoError(t, err)
	require.Empty(t, l4Ports(rSameIPCfgFinal.Services))
}

func TestGenerateNoiseKeypairAndBootstrapCodec(t *testing.T) {
	priv, pub, err := GenerateNoiseKeypair()
	require.NoError(t, err)
	privBytes, err := base64.StdEncoding.DecodeString(priv)
	require.NoError(t, err)
	pubBytes, err := base64.StdEncoding.DecodeString(pub)
	require.NoError(t, err)
	assert.Len(t, privBytes, 32)
	assert.Len(t, pubBytes, 32)
	assert.NotEqual(t, priv, pub)

	wrapped, err := EncodeBootstrapToken("https://ctrl.example.com/", bootstrapKindTunnel, "tun_abc123", "apac")
	require.NoError(t, err)
	assert.Contains(t, wrapped, "oftok1_")

	decoded, err := DecodeBootstrapToken(wrapped)
	require.NoError(t, err)
	assert.Equal(t, 1, decoded.Version)
	assert.Equal(t, "https://ctrl.example.com", decoded.ServerURL)
	assert.Equal(t, bootstrapKindTunnel, decoded.Kind)
	assert.Equal(t, "tun_abc123", decoded.Token)
	assert.Equal(t, "apac", decoded.PoolKey)
	assert.Equal(t, "tun_abc123", ExtractRawToken(wrapped, bootstrapKindTunnel))
	assert.Equal(t, "raw_secret", ExtractRawToken("raw_secret", bootstrapKindTunnel))
}

func TestRelayRegistrationNegotiationHeartbeatAndDeterministicEdgeRouting(t *testing.T) {
	ctx, gdb := setupTunnelTestDB(t)

	// 1. Register two relays (one co-located with edge-1, one remote lower-RTT).
	bootstrap, err := GetRelayBootstrapToken(ctx)
	require.NoError(t, err)
	_, err = ValidateRelayDiscoveryToken(ctx, bootstrap.BootstrapToken)
	require.NoError(t, err)

	reg1, err := RegisterRelay(ctx, nil, protocol.RelayRegisterRequest{
		RelayID:             "relay-edge1",
		Name:                "HK Edge1 Colocated",
		PublicAddr:          "198.51.100.10",
		TransportPort:       7443,
		GatewayPort:         8443,
		ZoneTag:             "hk-a",
		ColocatedEdgeNodeID: "edge-1",
		Weight:              100,
	}, "198.51.100.10")
	require.NoError(t, err)
	assert.NotEmpty(t, reg1.NoisePrivateKey)
	assert.NotEmpty(t, reg1.NoisePublicKey)
	assert.NotEmpty(t, reg1.GatewaySecret)

	reg2, err := RegisterRelay(ctx, nil, protocol.RelayRegisterRequest{
		RelayID:       "relay-fast",
		Name:          "HK Fast Remote",
		PublicAddr:    "198.51.100.20",
		TransportPort: 7443,
		GatewayPort:   8443,
		ZoneTag:       "hk-b",
		Weight:        120,
	}, "198.51.100.20")
	require.NoError(t, err)

	// 2. Create logical tunnel + HTTP proxy route + L4 TCP service.
	tunDeploy, err := CreateTunnel(ctx, TunnelInput{
		Name:               "Prod Intranet",
		HARelayCount:       2,
		PreferredTransport: "noise",
		AllowedTargetCIDRs: []string{"10.0.0.0/8"},
	})
	require.NoError(t, err)
	tunID := tunDeploy.Tunnel.ID

	zone := &model.Zone{Domain: "example.com"}
	require.NoError(t, gdb.Create(zone).Error)
	zd := &model.ZoneDomain{ZoneID: zone.ID, Domain: "app.example.com"}
	require.NoError(t, gdb.Create(zd).Error)
	route := &model.ProxyRoute{
		SiteName:             "app-tunnel",
		UpstreamType:         "tunnel",
		TunnelID:             &tunID,
		TunnelTargetAddr:     "10.0.0.5:8080",
		TunnelTargetProtocol: "http",
		Enabled:              true,
	}
	require.NoError(t, repository.CreateProxyRouteRecord(ctx, route))
	require.NoError(t, repository.BindZoneDomainTx(gdb, zd, route.ID))

	svc, err := CreateTunnelService(ctx, tunID, TunnelServiceInput{
		Name:        "ssh-admin",
		ServiceType: "tcp",
		RelayID:     reg2.ID,
		ListenPort:  2222,
		TargetAddr:  "10.0.0.5:22",
	})
	require.NoError(t, err)
	assert.Equal(t, 2222, svc.ListenPort)

	// 3. Connector pulls config and negotiates closest-2 attachments.
	tunModel, err := AuthenticateTunnelToken(ctx, tunDeploy.BootstrapToken)
	require.NoError(t, err)
	cfgResp, err := GetConnectorConfig(ctx, tunModel, "conn-alpha", false)
	require.NoError(t, err)
	assert.Len(t, cfgResp.CandidateRelays, 2)
	assert.Len(t, cfgResp.Routes, 1)
	assert.Equal(t, []string{"app.example.com"}, cfgResp.Routes[0].Domains)
	assert.Len(t, cfgResp.Services, 1)

	neg1, err := NegotiateConnectorAttachments(ctx, tunModel, protocol.TunnelNegotiateAttachmentsRequest{
		ConnectorID: "conn-alpha",
		Version:     "0.1.0",
		Desired: []protocol.TunnelDesiredAttachment{
			{RelayID: reg1.ID, Transport: "noise", RTTMs: 35},
			{RelayID: reg2.ID, Transport: "noise", RTTMs: 12},
		},
	}, "203.0.113.5")
	require.NoError(t, err)
	assert.Len(t, neg1.Attachments, 2)
	token1 := neg1.Attachments[0].SessionToken

	// Renewing same relay MUST preserve existing session_token so Rathole session isn't reset.
	neg2, err := NegotiateConnectorAttachments(ctx, tunModel, protocol.TunnelNegotiateAttachmentsRequest{
		ConnectorID: "conn-alpha",
		Desired: []protocol.TunnelDesiredAttachment{
			{RelayID: reg1.ID, Transport: "noise", RTTMs: 36},
			{RelayID: reg2.ID, Transport: "noise", RTTMs: 14},
		},
	}, "203.0.113.5")
	require.NoError(t, err)
	assert.Equal(t, token1, neg2.Attachments[0].SessionToken)

	// 4. Both relays pull runtime config and report verified attachments via heartbeat.
	relay1Model, err := AuthenticateRelayToken(ctx, reg1.AccessToken)
	require.NoError(t, err)
	relay2Model, err := AuthenticateRelayToken(ctx, reg2.AccessToken)
	require.NoError(t, err)

	relay1Cfg, err := GetRelayRuntimeConfig(ctx, relay1Model, false)
	require.NoError(t, err)
	assert.Len(t, relay1Cfg.Services, 1)
	relay2Cfg, err := GetRelayRuntimeConfig(ctx, relay2Model, false)
	require.NoError(t, err)
	assert.Len(t, relay2Cfg.Services, 2) // 1 http_ingress + 1 L4 tcp service bound to relay2

	hb1, err := HeartbeatRelay(ctx, relay1Model, protocol.RelayHeartbeatPayload{
		Version:          "0.1.0",
		ActiveConnectors: 1,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{
			{ConnectorID: "conn-alpha", ServiceName: relay1Cfg.Services[0].ServiceName, RTTMs: 35, ActiveStreams: 2},
		},
	}, "198.51.100.10")
	require.NoError(t, err)
	assert.True(t, hb1.ForceSync)

	hb2, err := HeartbeatRelay(ctx, relay2Model, protocol.RelayHeartbeatPayload{
		Version:          "0.1.0",
		ActiveConnectors: 1,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{
			{ConnectorID: "conn-alpha", ServiceName: relay2Cfg.Services[0].ServiceName, RTTMs: 12, ActiveStreams: 5},
		},
	}, "198.51.100.20")
	require.NoError(t, err)
	assert.True(t, hb2.ForceSync)

	// 5. Verify Edge tunnel-routing.v1 ordering:
	// - edge-1 (colocated with relay1) MUST rank relay1 first despite higher RTT (35 vs 12).
	// - edge-2 (remote) MUST rank relay2 first (lower RTT 12 vs 35).
	routingEdge1, err := BuildEdgeTunnelRouting(ctx, &model.OpenFlareNode{NodeID: "edge-1"})
	require.NoError(t, err)
	require.Len(t, routingEdge1.Tunnels, 1)
	require.Len(t, routingEdge1.Tunnels[0].Relays, 2)
	assert.Equal(t, "relay-edge1", routingEdge1.Tunnels[0].Relays[0].RelayPublicID)
	assert.True(t, routingEdge1.Tunnels[0].Relays[0].IsColocated)
	assert.Equal(t, "relay-fast", routingEdge1.Tunnels[0].Relays[1].RelayPublicID)

	// Determinism check: subsequent heartbeat with tiny RTT fluctuation must NOT change Edge snapshot.
	_, err = HeartbeatRelay(ctx, relay1Model, protocol.RelayHeartbeatPayload{
		Version: "0.1.0",
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{
			{ConnectorID: "conn-alpha", ServiceName: relay1Cfg.Services[0].ServiceName, RTTMs: 34, ActiveStreams: 9},
		},
	}, "198.51.100.10")
	require.NoError(t, err)
	routingEdge1Second, err := BuildEdgeTunnelRouting(ctx, &model.OpenFlareNode{NodeID: "edge-1"})
	require.NoError(t, err)
	assert.Equal(t, routingEdge1, routingEdge1Second)

	routingEdge2, err := BuildEdgeTunnelRouting(ctx, &model.OpenFlareNode{NodeID: "edge-2"})
	require.NoError(t, err)
	assert.Equal(t, "relay-fast", routingEdge2.Tunnels[0].Relays[0].RelayPublicID)
	assert.False(t, routingEdge2.Tunnels[0].Relays[0].IsColocated)

	// 6. Quarantine relay1 -> token invalid & removed from Edge routing.
	_, err = QuarantineRelay(ctx, reg1.ID, "compromised key")
	require.NoError(t, err)
	_, err = AuthenticateRelayToken(ctx, reg1.AccessToken)
	assert.Error(t, err)
	routingAfterQuarantine, err := BuildEdgeTunnelRouting(ctx, &model.OpenFlareNode{NodeID: "edge-1"})
	require.NoError(t, err)
	require.Len(t, routingAfterQuarantine.Tunnels[0].Relays, 1)
	assert.Equal(t, "relay-fast", routingAfterQuarantine.Tunnels[0].Relays[0].RelayPublicID)

	// 7. Revoke connector -> rejected and attachments removed.
	require.NoError(t, RevokeConnector(ctx, tunID, "conn-alpha"))
	revoked, err := CheckConnectorNotRevoked(ctx, tunID, "conn-alpha")
	require.NoError(t, err)
	assert.True(t, revoked)
	hbConn, err := HeartbeatConnector(ctx, tunModel, protocol.TunnelConnectorHeartbeatPayload{
		ConnectorID: "conn-alpha",
	}, "203.0.113.5")
	require.NoError(t, err)
	assert.True(t, hbConn.Revoked)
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
