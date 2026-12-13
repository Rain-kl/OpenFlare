// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package topology

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTopologyTestDB(t *testing.T) (context.Context, *gorm.DB) {
	t.Helper()
	gdb, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)
	require.NoError(t, gdb.AutoMigrate(
		&fixtures.OpenFlareNode{},
		&fixtures.OpenFlareNodeTag{},
		&fixtures.OpenFlareNodeTagBinding{},
		&fixtures.Tunnel{},
		&fixtures.TunnelConnector{},
		&fixtures.TunnelAttachment{},
		&fixtures.TunnelService{},
		&fixtures.ProxyRoute{},
		&fixtures.ComputeEdgeAttachment{},
		&fixtures.ComputePathObservation{},
	))
	return context.Background(), gdb
}

func TestTopologyReadsOnlyAssignedNodeTags(t *testing.T) {
	ctx, db := setupTopologyTestDB(t)
	edge := fixtures.OpenFlareNode{NodeID: "edge-tagged", Name: "Tagged", NodeType: "edge_node", OwnerUserID: 19}
	require.NoError(t, db.Create(&edge).Error)
	correct := fixtures.OpenFlareNodeTag{OwnerUserID: 19, Slug: "apac", Name: "Asia Pacific", Kind: "region"}
	foreign := fixtures.OpenFlareNodeTag{OwnerUserID: 21, Slug: "other", Name: "Other tenant", Kind: "ordinary"}
	require.NoError(t, db.Create(&correct).Error)
	require.NoError(t, db.Create(&foreign).Error)
	require.NoError(t, db.Create(&fixtures.OpenFlareNodeTagBinding{NodeID: edge.NodeID, TagID: correct.ID}).Error)
	require.NoError(t, db.Create(&fixtures.OpenFlareNodeTagBinding{NodeID: edge.NodeID, TagID: foreign.ID}).Error)
	got, err := read(ctx)
	require.NoError(t, err)
	require.Len(t, got.Nodes, 2)
	require.Empty(t, got.Nodes[0].Tags)
	require.Equal(t, []NodeTag{{TagID: correct.ID, Kind: "region", Name: "Asia Pacific"}}, got.Nodes[1].Tags)
}

func TestTopologyProjectsOnlyRealComputeObservationsAndDiagnosticStates(t *testing.T) {
	ctx, db := setupTopologyTestDB(t)
	now := time.Now().UTC()

	edge := fixtures.OpenFlareNode{
		NodeID: "edge-1", Name: "Edge-1", NodeType: "edge_node", Engine: "pingora",
		HostFingerprint: "host-a", LastSeenAt: &now, OwnerUserID: 42, TunnelIngressPort: 7443,
	}
	unprobedCompute := fixtures.OpenFlareNode{
		NodeID: "compute-unprobed", Name: "Unprobed Compute", NodeType: cpnode.OpenFlareComputeNodeType, Engine: "pingora",
		OwnerUserID: 42, HostFingerprint: "host-a", ComputeInvokeSocket: "/run/openflare-compute/function.sock",
		LastSeenAt: &now,
	}
	isolatedCompute := fixtures.OpenFlareNode{
		NodeID: "compute-isolated", Name: "Isolated Compute", NodeType: cpnode.OpenFlareComputeNodeType, Engine: "pingora",
		OwnerUserID: 42, HostFingerprint: "host-isolated", LastSeenAt: &now,
	}
	// Normal intranet Tunnel + connector must never generate a fake unix link to Compute.
	tun := fixtures.Tunnel{TunnelID: "tun-1", Name: "IntranetApp", AccessToken: "tun-tok", Enabled: true}
	require.NoError(t, db.Create(&edge).Error)
	require.NoError(t, db.Create(&unprobedCompute).Error)
	require.NoError(t, db.Create(&isolatedCompute).Error)
	require.NoError(t, db.Create(&tun).Error)
	require.NoError(t, db.Create(&fixtures.TunnelConnector{
		ConnectorID: "conn-1", TunnelID: tun.ID, Hostname: "intranet-box", Status: cptunnel.TunnelNodeStatusOnline, LastSeenAt: &now,
	}).Error)

	// Before probes or relay verification, only control heartbeats are visible.
	snap, err := read(ctx)
	require.NoError(t, err)
	require.Contains(t, snap.Nodes, Node{ID: controllerID, Kind: "controller", Name: "OpenFlare", Status: "online"})
	require.NotEmpty(t, snap.Links)
	for _, link := range snap.Links {
		require.Equal(t, controllerID, link.Source)
		require.Equal(t, "heartbeat", link.Protocol)
		require.Equal(t, linkStatusConnected, link.Status)
		require.Nil(t, link.RTTMs)
	}

	byName := make(map[string]Node, len(snap.Nodes))
	for _, n := range snap.Nodes {
		byName[n.Name] = n
	}
	require.Equal(t, candidateStatus, byName["Unprobed Compute"].Access)
	require.Equal(t, cpobs.ComputeDiagnosticNoCandidatePaths, byName["Isolated Compute"].Access)
	require.Equal(t, cpobs.ComputeDiagnosticNoCandidatePaths, byName["Isolated Compute"].DiagnosticCode)

	// 2. Real same-host unix probe succeeds, and real relay attachment + relay probe are observed.
	require.NoError(t, cpobs.UpsertComputePathObservations(ctx, []cpobs.ComputePathObservation{
		{
			EdgeNodeID: edge.ID, ComputeNodeID: unprobedCompute.ID, PathKind: cpobs.ComputePathKindLocalUnix,
			Source: "probe", Outcome: cpobs.ComputeOutcomeConnected, DiagnosticCode: cpobs.ComputeDiagnosticOK,
			RTTMs: 0.4, HTTPCode: 204, ObservedAt: now,
		},
		{
			EdgeNodeID: edge.ID, ComputeNodeID: isolatedCompute.ID, PathKind: cpobs.ComputePathKindEdgeMesh,
			Source: "probe", Outcome: cpobs.ComputeOutcomeExecutorNotReady, DiagnosticCode: cpobs.ComputeDiagnosticExecutorNotReady,
			RTTMs: 14.2, HTTPCode: 503, ObservedAt: now,
		},
	}))
	obsTime := now
	require.NoError(t, db.Create(&fixtures.ComputeEdgeAttachment{
		ComputeNodeID: isolatedCompute.ID, EdgeNodeID: edge.ID,
		ServiceName: fmt.Sprintf("compute_node_%d", isolatedCompute.ID),
		Transport:   cptunnel.TunnelTransportNoise, SessionToken: "cmp_tok",
		RTTMs: 9, ComputeVerified: true, RelayVerified: true,
		ObservedAt: &obsTime, LeaseExpiresAt: now.Add(time.Minute),
	}).Error)

	snap, err = read(ctx)
	require.NoError(t, err)
	byName = make(map[string]Node, len(snap.Nodes))
	for _, n := range snap.Nodes {
		byName[n.Name] = n
	}
	require.Equal(t, "verified_unix", byName["Unprobed Compute"].Access)
	require.Equal(t, cpobs.ComputeDiagnosticOK, byName["Unprobed Compute"].DiagnosticCode)
	require.Equal(t, cpobs.ComputeDiagnosticExecutorNotReady, byName["Isolated Compute"].Access)
	require.Equal(t, cpobs.ComputeDiagnosticExecutorNotReady, byName["Isolated Compute"].DiagnosticCode)

	require.Greater(t, len(snap.Links), 3)
	byProto := make(map[string]Link, len(snap.Links))
	for _, l := range snap.Links {
		byProto[l.Protocol] = l
	}
	require.Equal(t, "connected", byProto["unix"].Status)
	require.Equal(t, nodeID("edge", edge.ID), byProto["unix"].Source)
	require.Equal(t, nodeID("compute", unprobedCompute.ID), byProto["unix"].Target)

	require.Equal(t, "connected", byProto["noise"].Status)
	require.Equal(t, nodeID("edge", edge.ID), byProto["noise"].Source)
	require.Equal(t, nodeID("compute", isolatedCompute.ID), byProto["noise"].Target)

	require.Equal(t, "failed", byProto["quic"].Status)
	require.Equal(t, cpobs.ComputeDiagnosticExecutorNotReady, byProto["quic"].DiagnosticCode)

	// 3. Changing Edge host_fingerprint drops stale local_unix observation instead of reporting verified_unix.
	require.NoError(t, db.Model(&edge).Update("host_fingerprint", "host-b").Error)
	snap, err = read(ctx)
	require.NoError(t, err)
	for _, n := range snap.Nodes {
		if n.Name == "Unprobed Compute" {
			require.Equal(t, cpobs.ComputeDiagnosticNoCandidatePaths, n.Access)
		}
	}
	for _, l := range snap.Links {
		require.NotEqual(t, "unix", l.Protocol)
	}
}

func TestTopologyStreamSendsObservedSnapshot(t *testing.T) {
	ctx, db := setupTopologyTestDB(t)
	now := time.Now().UTC()
	require.NoError(t, db.WithContext(ctx).Create(&fixtures.OpenFlareNode{
		NodeID: "stream-edge", Name: "Stream Edge", LastSeenAt: &now,
	}).Error)
	router := gin.New()
	router.GET("/events", StreamHandler)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	client := &http.Client{Timeout: 3 * time.Second}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/events", nil)
	require.NoError(t, err)
	result, err := client.Do(request)
	require.NoError(t, err)
	defer func() { require.NoError(t, result.Body.Close()) }()
	require.Equal(t, http.StatusOK, result.StatusCode)
	require.Contains(t, result.Header.Get("Content-Type"), "text/event-stream")
	require.Equal(t, "no-store, no-transform", result.Header.Get("Cache-Control"))
	frame := bufio.NewScanner(result.Body)
	require.True(t, frame.Scan())
	require.Equal(t, "event:topology", frame.Text())
	require.True(t, frame.Scan())
	var snapshot Snapshot
	require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(frame.Text(), "data:")), &snapshot))
	require.Contains(t, snapshot.Nodes, Node{ID: controllerID, Kind: "controller", Name: "OpenFlare", Status: nodeStatusOnline})
	require.NotEmpty(t, snapshot.Links)
	require.Equal(t, "heartbeat", snapshot.Links[0].Protocol)
	require.Equal(t, controllerID, snapshot.Links[0].Source)
}
