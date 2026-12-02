// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"context"
	"fmt"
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
		&model.ComputeEdgeAttachment{},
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
	routes, err := buildComputeRoutes(ctx, &edge, []repository.ReadyComputeReplica{ready}, now)
	require.NoError(t, err)
	require.Empty(t, routes)
	changed, err := tunnel.VerifyEdgeTunnelReport(ctx, &edge, &protocol.TunnelIngressReport{
		Port: edge.TunnelIngressPort, ComputeSupported: true,
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{{ServiceName: grant.ServiceName, RTTMs: 9}},
	}, now)
	require.NoError(t, err)
	require.True(t, changed)
	routes, err = buildComputeRoutes(ctx, &edge, []repository.ReadyComputeReplica{ready}, now)
	require.NoError(t, err)
	require.Len(t, routes, 1)
	require.Equal(t, model.ComputePathKindEdgeIngress, routes[0].Replicas[0].Paths[0].Kind)
	remote := edge
	remote.ID, remote.NodeID = edge.ID+100, "remote"
	routes, err = buildComputeRoutes(ctx, &remote, []repository.ReadyComputeReplica{ready}, now)
	require.NoError(t, err)
	require.Len(t, routes, 1)
	require.Equal(t, []string{edge.NodeID}, routes[0].Replicas[0].Paths[0].MeshPeers)
	require.Equal(t, map[string]int64{edge.NodeID: 9}, routes[0].Replicas[0].Paths[0].MeshPeerRTTMs)
}

func TestComputeUnixAndMeshPaths(t *testing.T) {
	ctx, db := setupComputeOnboardingTestDB(t)
	now := time.Now().UTC()

	// Same-host Edge and Compute (host-A) use the invocation socket.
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
		CapabilitiesJSON:    fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability),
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
	require.Len(t, paths, 1)
	require.Equal(t, model.ComputePathKindLocalUnix, paths[0].Kind)
	require.Equal(t, "/run/openflare-compute/function.sock", paths[0].SocketPath)

	// The invocation socket is visible only to the same-host Edge.
	remoteEdge := model.OpenFlareNode{
		NodeID: "edge-remote", Name: "Remote Edge", NodeType: "edge_node", Engine: "pingora",
		OwnerUserID: 42, HostFingerprint: "host-b", LastSeenAt: &now,
	}
	require.NoError(t, db.Create(&remoteEdge).Error)

	// Remote Edge MUST NOT receive local_unix socket path.
	_, remoteRoutes, _, err := BuildComputeRouting(ctx, &remoteEdge)
	require.NoError(t, err)
	require.Empty(t, remoteRoutes)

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
	_, localRoutes, _, err := BuildComputeRouting(ctx, &localEdge)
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

	directive, err := EvaluateComputeOnboarding(ctx, &executor, now)
	require.NoError(t, err)
	require.False(t, directive.RelayRequired)
	attachments, err := repository.ListComputeEdgeAttachmentsForNode(ctx, executor.ID)
	require.NoError(t, err)
	require.Empty(t, attachments)
}
