// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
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
		&model.OpenFlareNode{},
		&model.TunnelRelayPool{},
		&model.TunnelRelay{},
		&model.Tunnel{},
		&model.TunnelConnector{},
		&model.TunnelAttachment{},
		&model.TunnelService{},
		&model.ProxyRoute{},
		&model.ComputeRelayAttachment{},
		&model.ComputePathObservation{},
	))
	return context.Background(), gdb
}

func TestTopologyProjectsOnlyRealComputeObservationsAndDiagnosticStates(t *testing.T) {
	ctx, db := setupTopologyTestDB(t)
	now := time.Now().UTC()

	edge := model.OpenFlareNode{
		NodeID: "edge-1", Name: "Edge-1", NodeType: "edge_node", Engine: "pingora",
		HostFingerprint: "host-a", LastSeenAt: &now,
	}
	unprobedCompute := model.OpenFlareNode{
		NodeID: "compute-unprobed", Name: "Unprobed Compute", NodeType: model.OpenFlareComputeNodeType, Engine: "pingora",
		HostFingerprint: "host-a", ComputeInvokeSocket: "/run/openflare-compute/function.sock",
		LastSeenAt: &now,
	}
	isolatedCompute := model.OpenFlareNode{
		NodeID: "compute-isolated", Name: "Isolated Compute", NodeType: model.OpenFlareComputeNodeType, Engine: "pingora",
		HostFingerprint: "host-isolated", LastSeenAt: &now,
	}
	relay := model.TunnelRelay{
		RelayID: "relay-1", Name: "Relay-1", AccessToken: "relay-tok", GatewaySecret: "gw-sec",
		PublicAddr: "198.51.100.2", TransportPort: 7443, GatewayPort: 8443,
		GatewayAddr: "relay.example.test", GatewayTLS: true, Status: model.TunnelNodeStatusOnline, LastSeenAt: &now,
	}
	// Normal intranet Tunnel + connector must never generate a fake unix link to Compute.
	tun := model.Tunnel{TunnelID: "tun-1", Name: "IntranetApp", AccessToken: "tun-tok", Enabled: true}
	require.NoError(t, db.Create(&edge).Error)
	require.NoError(t, db.Create(&unprobedCompute).Error)
	require.NoError(t, db.Create(&isolatedCompute).Error)
	require.NoError(t, db.Create(&relay).Error)
	require.NoError(t, db.Create(&tun).Error)
	require.NoError(t, db.Create(&model.TunnelConnector{
		ConnectorID: "conn-1", TunnelID: tun.ID, Hostname: "intranet-box", Status: model.TunnelNodeStatusOnline, LastSeenAt: &now,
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
	require.Equal(t, model.ComputeDiagnosticNoCandidatePaths, byName["Isolated Compute"].Access)
	require.Equal(t, model.ComputeDiagnosticNoCandidatePaths, byName["Isolated Compute"].DiagnosticCode)

	// 2. Real same-host unix probe succeeds, and real relay attachment + relay probe are observed.
	pool := model.TunnelRelayPool{PoolKey: "compute", Name: "Compute"}
	require.NoError(t, db.Create(&pool).Error)
	require.NoError(t, db.Model(&relay).Update("pool_id", pool.ID).Error)
	require.NoError(t, db.Model(&isolatedCompute).Updates(map[string]any{
		"compute_connection_mode": model.ComputePathKindRelay, "compute_relay_pool_id": pool.ID,
	}).Error)
	require.NoError(t, repository.UpsertComputePathObservations(ctx, []model.ComputePathObservation{
		{
			EdgeNodeID: edge.ID, ComputeNodeID: unprobedCompute.ID, PathKind: model.ComputePathKindLocalUnix,
			Source: "probe", Outcome: model.ComputeOutcomeConnected, DiagnosticCode: model.ComputeDiagnosticOK,
			RTTMs: 0.4, HTTPCode: 204, ObservedAt: now,
		},
		{
			EdgeNodeID: edge.ID, ComputeNodeID: isolatedCompute.ID, PathKind: model.ComputePathKindRelay, RelayID: relay.ID,
			Source: "probe", Outcome: model.ComputeOutcomeExecutorNotReady, DiagnosticCode: model.ComputeDiagnosticExecutorNotReady,
			RTTMs: 14.2, HTTPCode: 503, ObservedAt: now,
		},
	}))
	obsTime := now
	require.NoError(t, db.Create(&model.ComputeRelayAttachment{
		ComputeNodeID: isolatedCompute.ID, RelayID: relay.ID,
		ServiceName: fmt.Sprintf("compute_node_%d", isolatedCompute.ID),
		Transport:   model.TunnelTransportNoise, SessionToken: "cmp_tok",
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
	require.Equal(t, model.ComputeDiagnosticOK, byName["Unprobed Compute"].DiagnosticCode)
	require.Equal(t, model.ComputeDiagnosticExecutorNotReady, byName["Isolated Compute"].Access)
	require.Equal(t, model.ComputeDiagnosticExecutorNotReady, byName["Isolated Compute"].DiagnosticCode)

	require.Greater(t, len(snap.Links), 3)
	byProto := make(map[string]Link, len(snap.Links))
	for _, l := range snap.Links {
		byProto[l.Protocol] = l
	}
	require.Equal(t, "connected", byProto["unix"].Status)
	require.Equal(t, nodeID("edge", edge.ID), byProto["unix"].Source)
	require.Equal(t, nodeID("compute", unprobedCompute.ID), byProto["unix"].Target)

	require.Equal(t, "connected", byProto["noise"].Status)
	require.Equal(t, nodeID("relay", relay.ID), byProto["noise"].Source)
	require.Equal(t, nodeID("compute", isolatedCompute.ID), byProto["noise"].Target)

	require.Equal(t, "failed", byProto["relay"].Status)
	require.Equal(t, model.ComputeDiagnosticExecutorNotReady, byProto["relay"].DiagnosticCode)

	// 3. Changing Edge host_fingerprint drops stale local_unix observation instead of reporting verified_unix.
	require.NoError(t, db.Model(&edge).Update("host_fingerprint", "host-b").Error)
	snap, err = read(ctx)
	require.NoError(t, err)
	for _, n := range snap.Nodes {
		if n.Name == "Unprobed Compute" {
			require.Equal(t, model.ComputeDiagnosticNoCandidatePaths, n.Access)
		}
	}
	for _, l := range snap.Links {
		require.NotEqual(t, "unix", l.Protocol)
	}
}

func TestTopologyStreamSendsObservedSnapshot(t *testing.T) {
	ctx, db := setupTopologyTestDB(t)
	now := time.Now().UTC()
	require.NoError(t, db.WithContext(ctx).Create(&model.OpenFlareNode{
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
