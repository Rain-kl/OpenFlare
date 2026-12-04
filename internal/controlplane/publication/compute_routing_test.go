// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package publication

import (
	"fmt"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestComputeEdgeIngressRoutesOnlyVerifiedOwnerAttachments(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		now := time.Now().UTC()
		computeCap := fmt.Sprintf("[%q]", protocol.ComputeEdgeIngressCapability)
		edgeCaps := fmt.Sprintf("[%q,%q,%q]", protocol.TunnelIngressCapability, protocol.ComputeEdgeIngressCapability, protocol.EdgeMeshComputeCapability)

		edge := model.OpenFlareNode{
			NodeID: "ingress", NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora, OwnerUserID: 42,
			AccessToken: "ingress-fixture", IP: "192.0.2.10", TunnelIngressPort: 7443, TunnelIngressLivePort: 7443,
			LastSeenAt: &now, CapabilitiesJSON: edgeCaps, OFCPeerPort: 7444,
		}
		other := edge
		other.OwnerUserID, other.NodeID, other.AccessToken = 43, "other-ingress", "other-ingress-fixture"
		remoteEdge := model.OpenFlareNode{
			NodeID: "remote", NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora, OwnerUserID: 42,
			AccessToken: "remote-fixture", IP: "192.0.2.11", LastSeenAt: &now, CapabilitiesJSON: edgeCaps, OFCPeerPort: 7445,
		}
		executor := model.OpenFlareNode{
			NodeID: "private-executor", NodeType: cpnode.ComputeNodeType, Engine: cpnode.EnginePingora,
			OwnerUserID: 42, AccessToken: "private-executor-fixture", LastSeenAt: &now, CapabilitiesJSON: computeCap,
		}
		for _, n := range []*model.OpenFlareNode{&edge, &other, &remoteEdge, &executor} {
			require.NoError(t, conn.Create(n).Error)
		}

		project := fixtures.ComputeProject{Name: "edge-ingress-app", OwnerUserID: 42, IntentRevision: 1}
		require.NoError(t, conn.Create(&project).Error)
		dep := fixtures.ComputeDeployment{ProjectID: project.ID, UploadID: 1, Runtime: "wasi-http", PackageSHA256: "abc", PackageSize: 12}
		require.NoError(t, conn.Create(&dep).Error)
		require.NoError(t, conn.Create(&fixtures.ComputeTarget{
			ProjectID: project.ID, RegionID: 0, DeploymentID: dep.ID, Revision: 1,
		}).Error)
		readyUntil := now.Add(time.Minute)
		require.NoError(t, conn.Create(&fixtures.ComputePreparation{
			DeploymentID: dep.ID, ExecutorNodeID: executor.ID, RegionID: 0, Revision: 1, Serving: true, ReadyUntil: &readyUntil,
		}).Error)
		require.NoError(t, conn.Create(&fixtures.ProxyRoute{
			SiteName: "app.example", UpstreamType: "compute", ComputeProjectID: &project.ID, Enabled: true,
		}).Error)

		execCtx := cpcompute.ExecutorContext{
			ID:                    executor.ID,
			NodeID:                executor.NodeID,
			OwnerUserID:           executor.OwnerUserID,
			NodeType:              executor.NodeType,
			Engine:                executor.Engine,
			AccessToken:           executor.AccessToken,
			HasComputeEdgeIngress: true,
		}
		negotiate := func(edgeID uint) (*protocol.ComputeRelayNegotiateResponse, error) {
			return cpcompute.NegotiateRelays(ctx, execCtx, protocol.ComputeRelayNegotiateRequest{
				Desired: []protocol.TunnelDesiredAttachment{{RelayID: protocol.EdgeAttachmentTargetBase + edgeID, RTTMs: 9}},
			}, 0)
		}

		_, err := negotiate(other.ID)
		require.ErrorIs(t, err, cpcompute.ErrInvalidRelayRequest)

		grants, err := negotiate(edge.ID)
		require.NoError(t, err)
		require.Len(t, grants.Attachments, 1)
		grant := grants.Attachments[0]

		edgeCtx := cpnode.EdgeRoutingContext{
			ID:                    edge.ID,
			NodeID:                edge.NodeID,
			OwnerUserID:           edge.OwnerUserID,
			OFCPeerPort:           edge.OFCPeerPort,
			HasComputeEdgeIngress: true,
			HasEdgeMeshCompute:    true,
		}
		_, routes, _, err := BuildComputeRouting(ctx, edgeCtx)
		require.NoError(t, err)
		require.Empty(t, routes)

		changed, err := cpcompute.RecordEdgeHeartbeatComputeStates(ctx, edge.ID, now, map[string]struct{ RTTMs, ActiveStreams int64 }{
			grant.ServiceName: {RTTMs: 9, ActiveStreams: 0},
		})
		require.NoError(t, err)
		require.True(t, changed)

		_, routes, _, err = BuildComputeRouting(ctx, edgeCtx)
		require.NoError(t, err)
		require.Len(t, routes, 1)
		require.Equal(t, pathKindEdgeIngress, routes[0].Replicas[0].Paths[0].Kind)

		remoteCtx := cpnode.EdgeRoutingContext{
			ID:                    remoteEdge.ID,
			NodeID:                remoteEdge.NodeID,
			OwnerUserID:           remoteEdge.OwnerUserID,
			OFCPeerPort:           remoteEdge.OFCPeerPort,
			HasComputeEdgeIngress: true,
			HasEdgeMeshCompute:    true,
		}
		_, routes, _, err = BuildComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Len(t, routes, 1)
		require.Equal(t, []string{edge.NodeID}, routes[0].Replicas[0].Paths[0].MeshPeers)
		require.Equal(t, map[string]int64{edge.NodeID: 9}, routes[0].Replicas[0].Paths[0].MeshPeerRTTMs)
	})
}

func TestComputeUnixAndMeshPaths(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		now := time.Now().UTC()

		localEdge := model.OpenFlareNode{
			NodeID: "edge-local", Name: "Local Edge", NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora,
			OwnerUserID: 42, HostFingerprint: "host-a", LastSeenAt: &now,
		}
		require.NoError(t, conn.Create(&localEdge).Error)

		executor := model.OpenFlareNode{
			NodeID: "compute-1", Name: "Compute-1", NodeType: cpnode.ComputeNodeType, Engine: cpnode.EnginePingora,
			AccessToken:         "compute-access-token-1234567890abcd",
			OwnerUserID:         42,
			HostFingerprint:     "host-a",
			ComputeInvokeSocket: "/run/openflare-compute/function.sock",
			CapabilitiesJSON:    fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability),
			LastSeenAt:          &now,
		}
		require.NoError(t, conn.Create(&executor).Error)

		project := fixtures.ComputeProject{Name: "App", OwnerUserID: 42}
		require.NoError(t, conn.Create(&project).Error)
		dep := fixtures.ComputeDeployment{ProjectID: project.ID, UploadID: 1, Runtime: "wasi-http", PackageSHA256: "abc", PackageSize: 12}
		require.NoError(t, conn.Create(&dep).Error)
		require.NoError(t, conn.Create(&fixtures.ComputeTarget{
			ProjectID: project.ID, RegionID: 0, DeploymentID: dep.ID, Revision: 1,
		}).Error)
		readyUntil := now.Add(30 * time.Second)
		require.NoError(t, conn.Create(&fixtures.ComputePreparation{
			DeploymentID: dep.ID, ExecutorNodeID: executor.ID, RegionID: 0, Revision: 1, Serving: true, ReadyUntil: &readyUntil,
		}).Error)
		require.NoError(t, conn.Create(&fixtures.ProxyRoute{
			SiteName: "unix.example", UpstreamType: "compute", ComputeProjectID: &project.ID, Enabled: true,
		}).Error)

		localCtx := cpnode.EdgeRoutingContext{
			ID:              localEdge.ID,
			NodeID:          localEdge.NodeID,
			OwnerUserID:     localEdge.OwnerUserID,
			HostFingerprint: localEdge.HostFingerprint,
		}
		_, routes, _, err := BuildComputeRouting(ctx, localCtx)
		require.NoError(t, err)
		require.Len(t, routes, 1)
		require.Len(t, routes[0].Replicas, 1)
		paths := routes[0].Replicas[0].Paths
		require.Len(t, paths, 1)
		require.Equal(t, pathKindLocalUnix, paths[0].Kind)
		require.Equal(t, "/run/openflare-compute/function.sock", paths[0].SocketPath)

		remoteEdge := model.OpenFlareNode{
			NodeID: "edge-remote", Name: "Remote Edge", NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora,
			OwnerUserID: 42, HostFingerprint: "host-b", LastSeenAt: &now,
		}
		require.NoError(t, conn.Create(&remoteEdge).Error)

		remoteCtx := cpnode.EdgeRoutingContext{
			ID:              remoteEdge.ID,
			NodeID:          remoteEdge.NodeID,
			OwnerUserID:     remoteEdge.OwnerUserID,
			HostFingerprint: remoteEdge.HostFingerprint,
		}
		active, remoteRoutes, _, err := BuildComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Empty(t, remoteRoutes)
		require.Equal(t, []cpcompute.Release{{
			ProjectID: project.ID, DeploymentID: dep.ID, ReleaseSequence: 1,
		}}, active)

		for _, n := range []*model.OpenFlareNode{&localEdge, &remoteEdge} {
			require.NoError(t, conn.Model(n).Updates(map[string]any{
				"ofc_peer_port":     19943,
				"capabilities_json": fmt.Sprintf("[%q]", protocol.EdgeMeshComputeCapability),
			}).Error)
		}
		localCtx.OFCPeerPort = 19943
		localCtx.HasEdgeMeshCompute = true
		remoteCtx.OFCPeerPort = 19943
		remoteCtx.HasEdgeMeshCompute = true

		_, localRoutes, _, err := BuildComputeRouting(ctx, localCtx)
		require.NoError(t, err)
		localPath := localRoutes[0].Replicas[0].Paths[0]
		require.Equal(t, protocol.DirectComputePublicKey(executor.AccessToken), localPath.MeshKey)

		active, remoteRoutes, _, err = BuildComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Len(t, remoteRoutes, 1)
		require.Equal(t, active[0].DeploymentID, remoteRoutes[0].DeploymentID)
		require.Equal(t, active[0].ReleaseSequence, remoteRoutes[0].ReleaseSequence)
		meshPath := remoteRoutes[0].Replicas[0].Paths[0]
		require.Equal(t, pathKindEdgeMesh, meshPath.Kind)
		require.Equal(t, []string{localEdge.NodeID}, meshPath.MeshPeers)
		require.Empty(t, meshPath.SocketPath)
		require.Empty(t, meshPath.MeshKey)
		require.NotEmpty(t, meshPath.Grant)

		// Verify rolling vs non-rolling separation on a second deployment revision in region 0 and regional targets.
		dep2 := fixtures.ComputeDeployment{ProjectID: project.ID, UploadID: 2, Runtime: "wasi-http", PackageSHA256: "def", PackageSize: 16}
		require.NoError(t, conn.Create(&dep2).Error)
		require.NoError(t, conn.Model(&fixtures.ComputeTarget{}).Where("project_id = ? AND region_id = 0", project.ID).
			Updates(map[string]any{"deployment_id": dep2.ID, "revision": 2}).Error)
		rollingActive, rollingRoutes, _, err := BuildRollingComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Len(t, rollingActive, 1)
		require.Equal(t, dep2.ID, rollingActive[0].DeploymentID)
		require.True(t, rollingActive[0].Rolling)
		require.Len(t, rollingRoutes, 1)
		require.Equal(t, dep.ID, rollingRoutes[0].Replicas[0].DeploymentID)

		// Non-rolling Edge hides old deployment replicas when target points to dep2.
		_, nonRollingRoutes, _, err := BuildComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Empty(t, nonRollingRoutes)

		// Restore target to dep and verify quarantine suppresses OFC path.
		require.NoError(t, conn.Model(&fixtures.ComputeTarget{}).Where("project_id = ? AND region_id = 0", project.ID).
			Updates(map[string]any{"deployment_id": dep.ID, "revision": 1}).Error)
		require.NoError(t, conn.Model(&localEdge).Update("quarantined_at", &now).Error)
		_, remoteRoutes, _, err = BuildComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Empty(t, remoteRoutes)

		// The published pointer remains authoritative when every replica loses readiness.
		require.NoError(t, conn.Model(&fixtures.ComputePreparation{}).Where("deployment_id = ?", dep.ID).
			Update("ready_until", nil).Error)
		active, remoteRoutes, _, err = BuildComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Len(t, active, 1)
		require.Equal(t, dep.ID, active[0].DeploymentID)
		require.Empty(t, remoteRoutes)

		directive, err := cpcompute.EvaluateOnboarding(ctx, cpcompute.ExecutorContext{
			ID:          executor.ID,
			NodeID:      executor.NodeID,
			OwnerUserID: executor.OwnerUserID,
			NodeType:    executor.NodeType,
			Engine:      executor.Engine,
		}, now)
		require.NoError(t, err)
		require.False(t, directive.RelayRequired)
	})
}
