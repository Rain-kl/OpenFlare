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

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/internal/testhelper"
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
		&model.ComputeProject{},
		&model.ComputeDeployment{},
		&model.ComputePreparation{},
		&model.ComputeRelayAttachment{},
		&model.ComputePathObservation{},
		&model.ProxyRoute{},
	))
	return context.Background(), gdb
}

func TestComputeAutoOnboardingPriorityAndRelayFallback(t *testing.T) {
	ctx, db := setupComputeOnboardingTestDB(t)
	now := time.Now().UTC()

	// Seed an online Relay capable of Compute forwarding.
	gatewayURL := "https://relay.example.test:9443"
	regRelay, err := tunnel.CreateRelay(ctx, tunnel.RelayInput{
		Name: "Relay-1", PublicAddr: "198.51.100.10", ComputeGatewayURL: &gatewayURL,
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
		HostFingerprint: "host-a", LastSeenAt: &now,
	}
	require.NoError(t, db.Create(&localEdge).Error)

	executor := model.OpenFlareNode{
		NodeID: "compute-1", Name: "Compute-1", NodeType: model.OpenFlareComputeNodeType, Engine: "pingora",
		AccessToken:         "compute-access-token-1234567890abcd",
		HostFingerprint:     "host-a",
		ComputeInvokeSocket: "/run/openflare-compute/function.sock",
		ComputeDirectURL:    "https://compute-1.example.test:9444",
		CapabilitiesJSON:    fmt.Sprintf("[%q,%q]", protocol.ComputeExecutorCapability, protocol.ComputeDirectCapability),
		LastSeenAt:          &now,
	}
	require.NoError(t, db.Create(&executor).Error)

	// 1. Only same-host Edge exists -> covered by local_unix, so Relay is NOT required.
	directive, err := EvaluateComputeOnboarding(ctx, &executor, now)
	require.NoError(t, err)
	require.False(t, directive.RelayRequired)
	require.Equal(t, "covered_by_local_unix", directive.RelayReason)

	// Deploy an active project & ready replica to inspect priority order for localEdge.
	project := model.ComputeProject{Name: "App", ReleaseSequence: 1}
	require.NoError(t, db.Create(&project).Error)
	dep := model.ComputeDeployment{ProjectID: project.ID, ExecutorNodeID: executor.ID}
	require.NoError(t, db.Create(&dep).Error)
	require.NoError(t, db.Model(&project).Update("active_deployment_id", dep.ID).Error)
	readyUntil := now.Add(30 * time.Second)
	require.NoError(t, db.Create(&model.ComputePreparation{
		DeploymentID: dep.ID, ExecutorNodeID: executor.ID, ReadyUntil: &readyUntil,
	}).Error)
	require.NoError(t, db.Create(&model.ProxyRoute{
		UpstreamType: "compute", ComputeProjectID: &project.ID, Enabled: true,
	}).Error)

	routes, err := BuildComputeRoutes(ctx, &localEdge)
	require.NoError(t, err)
	require.Len(t, routes, 1)
	require.Len(t, routes[0].Replicas, 1)
	paths := routes[0].Replicas[0].Paths
	require.Len(t, paths, 2)
	require.Equal(t, model.ComputePathKindLocalUnix, paths[0].Kind)
	require.Equal(t, "/run/openflare-compute/function.sock", paths[0].SocketPath)
	require.Equal(t, model.ComputePathKindDirect, paths[1].Kind)
	require.Equal(t, "https://compute-1.example.test:9444", paths[1].URL)

	// 2. Add a remote Edge (host-b). Public Direct still looks reachable -> Relay still NOT required.
	remoteEdge := model.OpenFlareNode{
		NodeID: "edge-remote", Name: "Remote Edge", NodeType: "edge_node", Engine: "pingora",
		HostFingerprint: "host-b", LastSeenAt: &now,
	}
	require.NoError(t, db.Create(&remoteEdge).Error)

	directive, err = EvaluateComputeOnboarding(ctx, &executor, now)
	require.NoError(t, err)
	require.False(t, directive.RelayRequired)
	require.Equal(t, "covered_by_direct", directive.RelayReason)

	// Remote Edge MUST NOT receive local_unix socket path.
	remoteRoutes, err := BuildComputeRoutes(ctx, &remoteEdge)
	require.NoError(t, err)
	require.Len(t, remoteRoutes[0].Replicas[0].Paths, 1)
	require.Equal(t, model.ComputePathKindDirect, remoteRoutes[0].Replicas[0].Paths[0].Kind)

	// 3. Remote Edge observes direct HTTPS failing (`connection_failed`) -> Relay MUST activate automatically!
	require.NoError(t, PersistEdgeComputeObservations(ctx, &remoteEdge, []protocol.ComputePathObservationReport{{
		ComputeNodeID:  executor.ID,
		PathKind:       model.ComputePathKindDirect,
		Source:         "probe",
		Outcome:        model.ComputeOutcomeUnreachable,
		ObservedAtUnix: now.Unix(),
	}}, now))

	directive, err = EvaluateComputeOnboarding(ctx, &executor, now)
	require.NoError(t, err)
	require.True(t, directive.RelayRequired)
	require.Equal(t, "direct_and_unix_unavailable", directive.RelayReason)
	require.Len(t, directive.CandidateRelays, 1)
	require.Equal(t, relayModel.ID, directive.CandidateRelays[0].ID)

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
	_, err = tunnel.HeartbeatRelay(ctx, relayModel, protocol.RelayHeartbeatPayload{
		Capabilities: []string{protocol.ComputeIngressCapability},
		VerifiedAttachments: []protocol.RelayVerifiedAttachment{{
			ConnectorID: fmt.Sprintf("compute:%d", executor.ID),
			ServiceName: serviceName,
			RTTMs:       11,
		}},
	}, "198.51.100.10")
	require.NoError(t, err)

	// Remote Edge now receives Relay (healthy) ranked before penalized failed Direct, with valid Ed25519 grant.
	remoteRoutes, err = BuildComputeRoutes(ctx, &remoteEdge)
	require.NoError(t, err)
	remotePaths := remoteRoutes[0].Replicas[0].Paths
	require.Len(t, remotePaths, 2)
	require.Equal(t, model.ComputePathKindRelay, remotePaths[0].Kind)
	require.Equal(t, relayModel.ID, remotePaths[0].RelayID)
	require.Equal(t, model.ComputePathKindDirect, remotePaths[1].Kind)

	msg, encSig, ok := strings.Cut(remotePaths[0].Grant, ".")
	require.True(t, ok)
	pubRaw, err := base64.RawURLEncoding.DecodeString(relayRuntime.Services[0].ComputeCallKey)
	require.NoError(t, err)
	sigRaw, err := base64.RawURLEncoding.DecodeString(encSig)
	require.NoError(t, err)
	require.True(t, ed25519.Verify(pubRaw, []byte(msg), sigRaw))

	// Local Edge still prioritizes local_unix highest!
	localRoutes, err := BuildComputeRoutes(ctx, &localEdge)
	require.NoError(t, err)
	require.Equal(t, model.ComputePathKindLocalUnix, localRoutes[0].Replicas[0].Paths[0].Kind)

	// 4. Once Remote Edge observes direct recovering, Relay attachment is automatically torn down!
	later := now.Add(5 * time.Second)
	require.NoError(t, PersistEdgeComputeObservations(ctx, &remoteEdge, []protocol.ComputePathObservationReport{{
		ComputeNodeID:  executor.ID,
		PathKind:       model.ComputePathKindDirect,
		Source:         "probe",
		Outcome:        model.ComputeOutcomeConnected,
		RTTMs:          8.4,
		HTTPCode:       204,
		ObservedAtUnix: later.Unix(),
	}}, later))

	directive, err = EvaluateComputeOnboarding(ctx, &executor, later)
	require.NoError(t, err)
	require.False(t, directive.RelayRequired)
	require.Equal(t, "covered_by_direct", directive.RelayReason)

	atts, err := repository.ListComputeRelayAttachmentsForNode(ctx, executor.ID)
	require.NoError(t, err)
	require.Empty(t, atts)
}
