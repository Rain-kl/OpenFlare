// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupComputeOnboardingTestDB(t *testing.T) (context.Context, *gorm.DB) {
	t.Helper()
	gdb, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)
	require.NoError(t, gdb.AutoMigrate(
		&model.OpenFlareNode{},
		&model.TunnelRelayPool{},
		&model.TunnelRelay{},
		&model.Tunnel{},
		&model.TunnelConnector{},
		&model.TunnelAttachment{},
		&model.TunnelService{},
		&model.ComputeTarget{},
		&model.OpenFlareNodeTag{},
		&model.OpenFlareNodeTagBinding{},
		&model.ComputeProject{},
		&model.ComputeDeployment{},
		&model.ComputePreparation{},
		&model.ComputeRelayAttachment{},
		&model.ComputePathObservation{},
		&model.ProxyRoute{},
	))
	return context.Background(), gdb
}

func TestComputeEdgeIngressRoutesOnlyVerifiedOwnerAttachments(t *testing.T) {
	ctx, conn := setupComputeOnboardingTestDB(t)
	now := time.Now().UTC()
	computeCap := fmt.Sprintf("[%q]", protocol.ComputeEdgeIngressCapability)
	edgeCaps := fmt.Sprintf("[%q,%q,%q]", protocol.TunnelIngressCapability, protocol.ComputeEdgeIngressCapability, protocol.EdgeMeshComputeCapability)
	edge := model.OpenFlareNode{NodeID: "ingress", NodeType: "edge_node", Engine: "pingora", OwnerUserID: 42,
		AccessToken: "ingress-fixture", IP: "192.0.2.10", TunnelIngressPort: 7443, TunnelIngressLivePort: 7443, LastSeenAt: &now, CapabilitiesJSON: edgeCaps, OFCPeerPort: 7444}
	other := edge
	other.OwnerUserID, other.NodeID, other.AccessToken = 43, "other-ingress", "other-ingress-fixture"
	executor := model.OpenFlareNode{NodeID: "private-executor", NodeType: model.OpenFlareComputeNodeType, Engine: "pingora",
		OwnerUserID: 42, AccessToken: "private-executor-fixture", LastSeenAt: &now, CapabilitiesJSON: computeCap}
	for _, node := range []*model.OpenFlareNode{&edge, &other, &executor} {
		require.NoError(t, conn.Create(node).Error)
	}
	negotiation := func(id uint) (*protocol.ComputeRelayNegotiateResponse, error) {
		return NegotiateComputeRelays(ctx, &executor, protocol.ComputeRelayNegotiateRequest{
			Desired: []protocol.TunnelDesiredAttachment{{RelayID: protocol.EdgeAttachmentTargetBase + id, RTTMs: 9}},
		})
	}
	_, err := negotiation(other.ID)
	require.ErrorIs(t, err, ErrInvalidRelayRequest)
	grants, err := negotiation(edge.ID)
	require.NoError(t, err)
	require.Len(t, grants.Attachments, 1)
	grant := grants.Attachments[0]
	configuration, err := tunnel.DescribeEdgeTunnelIngress(ctx, &edge)
	require.NoError(t, err)
	require.Len(t, configuration.Services, 1)
	require.Equal(t, grant.Token, configuration.Services[0].Token)
	require.Equal(t, protocol.DirectComputePublicKey(executor.AccessToken), configuration.Services[0].ComputeCallKey)
	ready := repository.ReadyComputeReplica{NodeID: executor.ID, NodeType: executor.NodeType, NodeToken: executor.AccessToken,
		DeploymentID: 2, ProjectID: 1, ReadyUntil: now.Add(time.Minute)}
	routes, err := buildComputeRoutes(ctx, &edge, []repository.ReadyComputeReplica{ready}, nil, now)
	require.NoError(t, err)
	require.Empty(t, routes)
	changed, err := tunnel.VerifyEdgeTunnelReport(ctx, &edge, &protocol.TunnelIngressReport{
		Port: edge.TunnelIngressPort, ComputeSupported: true,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{{ServiceName: grant.ServiceName, RTTMs: 9}},
	}, now)
	require.NoError(t, err)
	require.True(t, changed)
	routes, err = buildComputeRoutes(ctx, &edge, []repository.ReadyComputeReplica{ready}, nil, now)
	require.NoError(t, err)
	require.Len(t, routes, 1)
	require.Equal(t, model.ComputePathKindEdgeIngress, routes[0].Replicas[0].Paths[0].Kind)
	remote := edge
	remote.ID, remote.NodeID = edge.ID+100, "remote"
	routes, err = buildComputeRoutes(ctx, &remote, []repository.ReadyComputeReplica{ready}, nil, now)
	require.NoError(t, err)
	require.Len(t, routes, 1)
	require.Equal(t, []string{edge.NodeID}, routes[0].Replicas[0].Paths[0].MeshPeers)
}

func TestComputeConnectionModesAndRelayPool(t *testing.T) {
	ctx, db := setupComputeOnboardingTestDB(t)
	now := time.Now().UTC()

	// Seed an online Relay capable of Compute forwarding.
	selectedPool := model.TunnelRelayPool{PoolKey: "compute-selected", Name: "Selected"}
	require.NoError(t, db.Create(&selectedPool).Error)
	regRelay, err := tunnel.CreateRelay(ctx, tunnel.RelayInput{
		Name: "Relay-1", PublicAddr: "198.51.100.10", PoolID: selectedPool.ID,
	})
	require.NoError(t, err)
	relayModel, err := tunnel.AuthenticateRelayToken(ctx, regRelay.AccessToken)
	require.NoError(t, err)
	_, err = tunnel.HeartbeatRelay(ctx, relayModel, protocol.RelayHeartbeatPayload{
		Capabilities: []string{protocol.ComputeIngressCapability},
	}, "198.51.100.10")
	require.NoError(t, err)

	// Same-host Edge + Compute (host-A) + Direct URL configured.
	localEdge := model.OpenFlareNode{
		NodeID: "edge-local", Name: "Local Edge", NodeType: "edge_node", Engine: "pingora",
		OwnerUserID: 42, HostFingerprint: "host-a", LastSeenAt: &now,
	}
	require.NoError(t, db.Create(&localEdge).Error)

	executor := model.OpenFlareNode{
		NodeID: "compute-1", Name: "Compute-1", NodeType: model.OpenFlareComputeNodeType, Engine: "pingora",
		AccessToken:         "compute-access-token-1234567890abcd",
		OwnerUserID:         42,
		HostFingerprint:     "host-a",
		ComputeInvokeSocket: "/run/openflare-compute/function.sock",
		ComputeDirectURL:    "https://compute-1.example.test:9444",
		CapabilitiesJSON:    fmt.Sprintf("[%q,%q]", protocol.ComputeExecutorCapability, protocol.ComputeDirectCapability),
		LastSeenAt:          &now,
	}
	require.NoError(t, db.Create(&executor).Error)

	// Deploy a regional main target & ready serving replica to inspect priority order for localEdge.
	project := model.ComputeProject{Name: "App", OwnerUserID: 42}
	require.NoError(t, db.Create(&project).Error)
	dep := model.ComputeDeployment{ProjectID: project.ID, UploadID: 1}
	require.NoError(t, db.Create(&dep).Error)
	require.NoError(t, db.Create(&model.ComputeTarget{
		ProjectID: project.ID, RegionID: 0, DeploymentID: dep.ID, Revision: 1,
	}).Error)
	readyUntil := now.Add(30 * time.Second)
	require.NoError(t, db.Create(&model.ComputePreparation{
		DeploymentID: dep.ID, ExecutorNodeID: executor.ID, RegionID: 0, Revision: 1, Serving: true, ReadyUntil: &readyUntil,
	}).Error)
	require.NoError(t, db.Create(&model.ProxyRoute{
		UpstreamType: "compute", ComputeProjectID: &project.ID, Enabled: true,
	}).Error)

	_, routes, _, err := BuildComputeRouting(ctx, &localEdge)
	require.NoError(t, err)
	require.Len(t, routes, 1)
	require.Len(t, routes[0].Replicas, 1)
	paths := routes[0].Replicas[0].Paths
	require.Len(t, paths, 2)
	require.Equal(t, model.ComputePathKindLocalUnix, paths[0].Kind)
	require.Equal(t, "/run/openflare-compute/function.sock", paths[0].SocketPath)
	require.Equal(t, model.ComputePathKindDirect, paths[1].Kind)
	require.Equal(t, "https://compute-1.example.test:9444", paths[1].URL)

	// Legacy instances can use local or direct paths. A remote Edge only receives Direct.
	remoteEdge := model.OpenFlareNode{
		NodeID: "edge-remote", Name: "Remote Edge", NodeType: "edge_node", Engine: "pingora",
		OwnerUserID: 42, HostFingerprint: "host-b", LastSeenAt: &now,
	}
	require.NoError(t, db.Create(&remoteEdge).Error)

	// Remote Edge MUST NOT receive local_unix socket path.
	_, remoteRoutes, _, err := BuildComputeRouting(ctx, &remoteEdge)
	require.NoError(t, err)
	require.Len(t, remoteRoutes[0].Replicas[0].Paths, 1)
	require.Equal(t, model.ComputePathKindDirect, remoteRoutes[0].Replicas[0].Paths[0].Kind)

	// A failed Direct probe cannot enable Relay without selecting a pool.
	require.NoError(t, PersistEdgeComputeObservations(ctx, &remoteEdge, []protocol.ComputePathObservationReport{{
		ComputeNodeID:  executor.ID,
		PathKind:       model.ComputePathKindDirect,
		Source:         "probe",
		Outcome:        model.ComputeOutcomeUnreachable,
		ObservedAtUnix: now.Unix(),
	}}, now))

	directive, err := EvaluateComputeOnboarding(ctx, &executor, now)
	require.NoError(t, err)
	require.False(t, directive.RelayRequired)
	require.Empty(t, directive.CandidateRelays)

	// Explicit Relay mode limits candidates and leases to the selected pool.
	selectedPoolID := relayModel.PoolID
	otherPool := model.TunnelRelayPool{PoolKey: "compute-other", Name: "Other"}
	require.NoError(t, db.Create(&otherPool).Error)
	otherRelay := model.TunnelRelay{
		RelayID: "compute-other-relay", Name: "Other Relay", PoolID: otherPool.ID,
		PublicAddr: "198.51.100.11", LastSeenAt: &now,
		CapabilitiesJSON: fmt.Sprintf("[%q]", protocol.ComputeIngressCapability),
	}
	require.NoError(t, db.Create(&otherRelay).Error)
	executor.ComputeConnectionMode = model.ComputePathKindRelay
	executor.ComputeRelayPoolID = selectedPoolID
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &executor, "compute_connection_mode", "compute_relay_pool_id"))
	directive, err = EvaluateComputeOnboarding(ctx, &executor, now)
	require.NoError(t, err)
	require.True(t, directive.RelayRequired)
	require.Len(t, directive.CandidateRelays, 1)
	require.Equal(t, relayModel.ID, directive.CandidateRelays[0].ID)
	require.Equal(t, relayModel.PublicAddr, directive.CandidateRelays[0].GatewayAddr)
	require.Equal(t, relayModel.GatewayPort, directive.CandidateRelays[0].GatewayPort)
	_, err = NegotiateComputeRelays(ctx, &executor, protocol.ComputeRelayNegotiateRequest{
		Desired: []protocol.TunnelDesiredAttachment{{RelayID: otherRelay.ID, Transport: "noise"}},
	})
	require.ErrorIs(t, err, ErrInvalidRelayRequest)

	// Negotiate direct Compute <-> Relay attachment (no of_tunnels involved).
	negResp, err := NegotiateComputeRelays(ctx, &executor, protocol.ComputeRelayNegotiateRequest{
		Desired: []protocol.TunnelDesiredAttachment{{RelayID: relayModel.ID, Transport: "noise", RTTMs: 12}},
	})
	require.NoError(t, err)
	require.Len(t, negResp.Attachments, 1)
	serviceName := negResp.Attachments[0].ServiceName
	require.Equal(t, RelayServiceName(executor.ID), serviceName)

	// Relay runtime config receives compute_ingress keyed by compute_node_id and ComputeCallKey.
	relayRuntime, err := tunnel.GetRelayRuntimeConfig(ctx, relayModel, true)
	require.NoError(t, err)
	require.Len(t, relayRuntime.Services, 1)
	require.Equal(t, protocol.ComputeIngressService, relayRuntime.Services[0].ServiceType)
	require.Equal(t, executor.ID, relayRuntime.Services[0].ComputeNodeID)
	require.Zero(t, relayRuntime.Services[0].TunnelID)
	require.Equal(t, protocol.DirectComputePublicKey(executor.AccessToken), relayRuntime.Services[0].ComputeCallKey)

	// Relay heartbeat verifies the Compute Noise session.
	useTLS := true
	_, err = tunnel.HeartbeatRelay(ctx, relayModel, protocol.RelayHeartbeatPayload{
		Capabilities: []string{protocol.ComputeIngressCapability},
		GatewayAddr:  "relay.example.test",
		GatewayPort:  9443,
		GatewayTLS:   &useTLS,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{{
			ConnectorID: fmt.Sprintf("compute:%d", executor.ID),
			ServiceName: serviceName,
			RTTMs:       11,
		}},
	}, "198.51.100.10")
	require.NoError(t, err)

	// Remote Edge receives only the selected Relay path and a valid Ed25519 grant.
	_, remoteRoutes, _, err = BuildComputeRouting(ctx, &remoteEdge)
	require.NoError(t, err)
	remotePaths := remoteRoutes[0].Replicas[0].Paths
	require.Len(t, remotePaths, 1)
	require.Equal(t, model.ComputePathKindRelay, remotePaths[0].Kind)
	require.Equal(t, relayModel.ID, remotePaths[0].RelayID)
	require.Equal(t, "https://relay.example.test:9443", remotePaths[0].URL)

	msg, encSig, ok := strings.Cut(remotePaths[0].Grant, ".")
	require.True(t, ok)
	pubRaw, err := base64.RawURLEncoding.DecodeString(relayRuntime.Services[0].ComputeCallKey)
	require.NoError(t, err)
	sigRaw, err := base64.RawURLEncoding.DecodeString(encSig)
	require.NoError(t, err)
	require.True(t, ed25519.Verify(pubRaw, []byte(msg), sigRaw))

	probe, err := BuildComputeConnectivityProbe(ctx, &localEdge, &executor)
	require.NoError(t, err)
	require.Len(t, probe.Paths, 1)
	require.Equal(t, model.ComputePathKindRelay, probe.Paths[0].Kind)

	// Changing the pool immediately excludes its former attachment from the Edge and Relay manifests.
	executor.ComputeRelayPoolID = otherPool.ID
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &executor, "compute_relay_pool_id"))
	probe, err = BuildComputeConnectivityProbe(ctx, &localEdge, &executor)
	require.NoError(t, err)
	require.Empty(t, probe.Paths)
	relayRuntime, err = tunnel.GetRelayRuntimeConfig(ctx, relayModel, true)
	require.NoError(t, err)
	require.Empty(t, relayRuntime.Services)

	executor.ComputeRelayPoolID = 0
	executor.ComputeConnectionMode = model.ComputePathKindDirect
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &executor, "compute_connection_mode", "compute_relay_pool_id"))
	_, localRoutes, _, err := BuildComputeRouting(ctx, &localEdge)
	require.NoError(t, err)
	require.Len(t, localRoutes[0].Replicas[0].Paths, 1)
	require.Equal(t, model.ComputePathKindDirect, localRoutes[0].Replicas[0].Paths[0].Kind)

	executor.ComputeConnectionMode = model.ComputePathKindLocalUnix
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &executor, "compute_connection_mode"))
	_, localRoutes, _, err = BuildComputeRouting(ctx, &localEdge)
	require.NoError(t, err)
	require.Len(t, localRoutes[0].Replicas[0].Paths, 1)
	require.Equal(t, model.ComputePathKindLocalUnix, localRoutes[0].Replicas[0].Paths[0].Kind)
	active, remoteRoutes, _, err := BuildComputeRouting(ctx, &remoteEdge)
	require.NoError(t, err)
	require.Empty(t, remoteRoutes)
	require.Equal(t, []model.ComputeRelease{{
		ProjectID: project.ID, DeploymentID: dep.ID, ReleaseSequence: 1,
	}}, active)

	for _, edge := range []*model.OpenFlareNode{&localEdge, &remoteEdge} {
		edge.OFCPeerPort = 19943
		edge.CapabilitiesJSON = fmt.Sprintf("[%q]", protocol.EdgeMeshComputeCapability)
		require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, edge, "ofc_peer_port", "capabilities_json"))
	}
	_, localRoutes, _, err = BuildComputeRouting(ctx, &localEdge)
	require.NoError(t, err)
	localPath := localRoutes[0].Replicas[0].Paths[0]
	require.Equal(t, protocol.DirectComputePublicKey(executor.AccessToken), localPath.MeshKey)
	active, remoteRoutes, _, err = BuildComputeRouting(ctx, &remoteEdge)
	require.NoError(t, err)
	require.Len(t, remoteRoutes, 1)
	require.Equal(t, active[0].DeploymentID, remoteRoutes[0].DeploymentID)
	require.Equal(t, active[0].ReleaseSequence, remoteRoutes[0].ReleaseSequence)
	meshPath := remoteRoutes[0].Replicas[0].Paths[0]
	require.Equal(t, model.ComputePathKindEdgeMesh, meshPath.Kind)
	require.Equal(t, []string{localEdge.NodeID}, meshPath.MeshPeers)
	require.Empty(t, meshPath.SocketPath)
	require.Empty(t, meshPath.MeshKey)
	require.NotEmpty(t, meshPath.Grant)

	// A quarantined colocated Edge cannot receive new OFC calls.
	localEdge.QuarantinedAt = &now
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, &localEdge, "quarantined_at"))
	_, remoteRoutes, _, err = BuildComputeRouting(ctx, &remoteEdge)
	require.NoError(t, err)
	require.Empty(t, remoteRoutes)

	// The published pointer remains authoritative when every replica loses readiness.
	require.NoError(t, db.Model(&model.ComputePreparation{}).Where("deployment_id = ?", dep.ID).
		Update("ready_until", nil).Error)
	active, remoteRoutes, _, err = BuildComputeRouting(ctx, &remoteEdge)
	require.NoError(t, err)
	require.Len(t, active, 1)
	require.Equal(t, dep.ID, active[0].DeploymentID)
	require.Empty(t, remoteRoutes)

	directive, err = EvaluateComputeOnboarding(ctx, &executor, now)
	require.NoError(t, err)
	require.False(t, directive.RelayRequired)
	attachments, err := repository.ListComputeRelayAttachmentsForNode(ctx, executor.ID)
	require.NoError(t, err)
	require.Empty(t, attachments)
}
