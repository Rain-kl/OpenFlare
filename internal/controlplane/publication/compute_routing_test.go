// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"fmt"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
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

		edge := fixtures.OpenFlareNode{
			NodeID: "ingress", NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora, OwnerUserID: 42,
			AccessToken: "ingress-fixture", IP: "192.0.2.10", TunnelIngressPort: 7443, TunnelIngressLivePort: 7443,
			LastSeenAt: &now, CapabilitiesJSON: edgeCaps, OFCPeerPort: 7444,
		}
		other := edge
		other.OwnerUserID, other.NodeID, other.AccessToken = 43, "other-ingress", "other-ingress-fixture"
		remoteEdge := fixtures.OpenFlareNode{
			NodeID: "remote", NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora, OwnerUserID: 42,
			AccessToken: "remote-fixture", IP: "192.0.2.11", LastSeenAt: &now, CapabilitiesJSON: edgeCaps, OFCPeerPort: 7445,
		}
		executor := fixtures.OpenFlareNode{
			NodeID: "private-executor", NodeType: cpnode.ComputeNodeType, Engine: cpnode.EnginePingora,
			OwnerUserID: 42, AccessToken: "private-executor-fixture", LastSeenAt: &now, CapabilitiesJSON: computeCap,
		}
		for _, n := range []*fixtures.OpenFlareNode{&edge, &other, &remoteEdge, &executor} {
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
		_, routes, _, err := BuildRollingComputeRouting(ctx, edgeCtx)
		require.NoError(t, err)
		require.Empty(t, routes)

		changed, err := cpcompute.RecordEdgeHeartbeatComputeStates(ctx, edge.ID, now, map[string]struct{ RTTMs, ActiveStreams int64 }{
			grant.ServiceName: {RTTMs: 9, ActiveStreams: 0},
		})
		require.NoError(t, err)
		require.True(t, changed)

		_, routes, _, err = BuildRollingComputeRouting(ctx, edgeCtx)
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
		_, routes, _, err = BuildRollingComputeRouting(ctx, remoteCtx)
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

		localEdge := fixtures.OpenFlareNode{
			NodeID: "edge-local", Name: "Local Edge", NodeType: cpnode.EdgeNodeType, Engine: cpnode.EnginePingora,
			OwnerUserID: 42, HostFingerprint: "host-a", LastSeenAt: &now,
		}
		require.NoError(t, conn.Create(&localEdge).Error)

		executor := fixtures.OpenFlareNode{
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
		_, routes, _, err := BuildRollingComputeRouting(ctx, localCtx)
		require.NoError(t, err)
		require.Len(t, routes, 1)
		require.Len(t, routes[0].Replicas, 1)
		paths := routes[0].Replicas[0].Paths
		require.Len(t, paths, 1)
		require.Equal(t, pathKindLocalUnix, paths[0].Kind)
		require.Equal(t, "/run/openflare-compute/function.sock", paths[0].SocketPath)

		remoteEdge := fixtures.OpenFlareNode{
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
		active, remoteRoutes, _, err := BuildRollingComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Empty(t, remoteRoutes)
		require.Equal(t, []cpcompute.Release{{
			ProjectID: project.ID, DeploymentID: dep.ID, ReleaseSequence: 1, Rolling: true,
		}}, active)

		for _, n := range []*fixtures.OpenFlareNode{&localEdge, &remoteEdge} {
			require.NoError(t, conn.Model(n).Updates(map[string]any{
				"ofc_peer_port":     19943,
				"capabilities_json": fmt.Sprintf("[%q]", protocol.EdgeMeshComputeCapability),
			}).Error)
		}
		localCtx.OFCPeerPort = 19943
		localCtx.HasEdgeMeshCompute = true
		remoteCtx.OFCPeerPort = 19943
		remoteCtx.HasEdgeMeshCompute = true

		_, localRoutes, _, err := BuildRollingComputeRouting(ctx, localCtx)
		require.NoError(t, err)
		localPath := localRoutes[0].Replicas[0].Paths[0]
		require.Equal(t, protocol.DirectComputePublicKey(executor.AccessToken), localPath.MeshKey)

		active, remoteRoutes, _, err = BuildRollingComputeRouting(ctx, remoteCtx)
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

		// A new regional target must not hide a ready replica still serving the previous package.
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
		require.Equal(t, dep2.ID, rollingRoutes[0].DeploymentID)
		require.Len(t, rollingRoutes[0].Replicas, 1)
		require.Equal(t, dep.ID, rollingRoutes[0].Replicas[0].DeploymentID)

		// Restore target to dep and verify quarantine suppresses OFC path.
		require.NoError(t, conn.Model(&fixtures.ComputeTarget{}).Where("project_id = ? AND region_id = 0", project.ID).
			Updates(map[string]any{"deployment_id": dep.ID, "revision": 1}).Error)
		require.NoError(t, conn.Model(&localEdge).Update("quarantined_at", &now).Error)
		_, remoteRoutes, _, err = BuildRollingComputeRouting(ctx, remoteCtx)
		require.NoError(t, err)
		require.Empty(t, remoteRoutes)

		// The published pointer remains authoritative when every replica loses readiness.
		require.NoError(t, conn.Model(&fixtures.ComputePreparation{}).Where("deployment_id = ?", dep.ID).
			Update("ready_until", nil).Error)
		active, remoteRoutes, _, err = BuildRollingComputeRouting(ctx, remoteCtx)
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

func TestComputeRoutingOrdersRegionsAndOmitsUnreachableGroups(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		now := time.Now().UTC()
		until := now.Add(time.Minute)
		create := func(row any) {
			t.Helper()
			require.NoError(t, conn.Create(row).Error)
		}
		const owner, west = 42, 92
		create(&fixtures.OpenFlareNodeTag{ID: west, OwnerUserID: owner, Kind: cpnode.NodeTagRegion, Name: "West", Slug: "west"})
		for _, id := range []uint{88, 77, 66, 55, 44, 33} {
			node := fixtures.OpenFlareNode{
				ID: id, OwnerUserID: owner, NodeID: fmt.Sprintf("node-%d", id), Engine: cpnode.EnginePingora,
				NodeType: cpnode.ComputeNodeType, AccessToken: fmt.Sprintf("fixture-%032d", id), LastSeenAt: &now,
				HostFingerprint: "same-host", ComputeInvokeSocket: "/run/openflare-compute/function.sock",
			}
			switch id {
			case 55:
				node.NodeType = cpnode.EdgeNodeType
			case 44:
				node.HostFingerprint = "unreachable"
			}
			create(&node)
			if id == 88 || id == 66 {
				create(&fixtures.OpenFlareNodeTagBinding{NodeID: node.NodeID, TagID: west})
			}
		}
		for _, project := range []uint{22, 11} {
			create(&fixtures.ComputeProject{ID: project, OwnerUserID: owner, Name: fmt.Sprintf("app-%d", project)})
		}
		// Deployment and insertion order differ from the published project/region order.
		for i, g := range []struct {
			project, region uint
			nodes           []uint
		}{{22, west, []uint{88}}, {11, 0, []uint{77, 55, 33}}, {22, 0, []uint{44}}, {11, west, []uint{88, 66}}} {
			dep := uint(i + 100)
			create(&fixtures.ComputeDeployment{ID: dep, ProjectID: g.project, UploadID: uint64(dep), Runtime: "wasi-http"})
			create(&fixtures.ComputeTarget{ProjectID: g.project, DeploymentID: dep, RegionID: g.region, Revision: 2})
			create(&fixtures.ProxyRoute{SiteName: fmt.Sprintf("app-%d.example", dep), UpstreamType: "compute",
				ComputeProjectID: &g.project, ComputeRegionID: g.region, Enabled: true})
			for _, id := range g.nodes {
				create(&fixtures.ComputePreparation{DeploymentID: dep, ExecutorNodeID: id, RegionID: g.region, Serving: true, ReadyUntil: &until})
			}
		}

		edge := cpnode.EdgeRoutingContext{ID: 55, NodeID: "node-55", OwnerUserID: owner, HostFingerprint: "same-host"}
		releases, routes, probes, err := BuildRollingComputeRouting(t.Context(), edge)
		require.NoError(t, err)
		require.Len(t, releases, 4)
		require.Len(t, routes, 3)
		require.Equal(t, uint(101), routes[0].LocalDeployment)
		var got [][3]uint
		for _, route := range routes {
			for _, replica := range route.Replicas {
				got = append(got, [3]uint{route.ProjectID, route.RegionID, replica.NodeID})
			}
		}
		require.Equal(t, [][3]uint{{11, 0, 33}, {11, 0, 77}, {11, west, 66}, {11, west, 88}, {22, west, 88}}, got)
		var probeIDs []uint
		for _, probe := range probes {
			probeIDs = append(probeIDs, probe.NodeID)
		}
		require.Equal(t, []uint{33, 66, 77, 88}, probeIDs)
	})
}
