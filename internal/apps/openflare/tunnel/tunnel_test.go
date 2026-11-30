// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"

	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/internal/testhelper"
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
	cfgResp, err := GetConnectorConfig(ctx, tunModel, "conn-alpha")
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

func TestComputeTunnelPublishesOnlyVerifiedActiveRelease(t *testing.T) {
	ctx, db := setupTunnelTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ComputeProject{}, &model.ComputeDeployment{}, &model.ComputePreparation{}))
	node := model.OpenFlareNode{NodeID: "private", NodeType: model.OpenFlareComputeNodeType, Engine: "pingora"}
	require.NoError(t, db.Create(&node).Error)
	edge := model.OpenFlareNode{ID: 9, NodeID: "edge-9", NodeType: "edge_node"}
	bound, err := CreateTunnel(ctx, TunnelInput{Name: "Compute", ComputeNodeID: &node.ID})
	require.NoError(t, err)
	_, err = CreateTunnel(ctx, TunnelInput{Name: "Duplicate", ComputeNodeID: &node.ID})
	require.ErrorContains(t, err, errComputeTunnelNodeBound)
	_, err = CreateTunnelService(ctx, bound.Tunnel.ID, TunnelServiceInput{})
	require.ErrorContains(t, err, errComputeTunnelOnly)
	tun, err := AuthenticateTunnelToken(ctx, bound.AccessToken)
	require.NoError(t, err)
	endpoint := "https://relay.example.test:9443"
	registered, err := CreateRelay(ctx, RelayInput{Name: "Relay", PublicAddr: "127.0.0.1", ComputeGatewayURL: &endpoint})
	require.NoError(t, err)
	relay, err := AuthenticateRelayToken(ctx, registered.AccessToken)
	require.NoError(t, err)
	caps := []string{protocol.ComputeIngressCapability}
	hb := protocol.RelayHeartbeatPayload{Capabilities: caps}
	_, err = HeartbeatRelay(ctx, relay, hb, "127.0.0.1")
	require.NoError(t, err)
	relay, err = AuthenticateRelayToken(ctx, registered.AccessToken)
	require.NoError(t, err)
	config, err := GetConnectorConfig(ctx, tun, "compute-connector")
	require.NoError(t, err)
	require.Equal(t, bound.ComputeCallKey, config.ComputeCallKey)
	require.Len(t, config.CandidateRelays, 1)
	require.Equal(t, 9443, config.CandidateRelays[0].GatewayPort)
	require.True(t, config.CandidateRelays[0].GatewayTLS)
	req := protocol.TunnelNegotiateAttachmentsRequest{
		ConnectorID: "compute-connector",
		Desired:     []protocol.TunnelDesiredAttachment{{RelayID: relay.ID, Transport: "noise"}},
	}
	_, err = NegotiateConnectorAttachments(ctx, tun, req, "")
	require.ErrorContains(t, err, errComputeTunnelCapability)
	req.Capabilities = caps
	grant, err := NegotiateConnectorAttachments(ctx, tun, req, "")
	require.NoError(t, err)
	relayConfig, err := GetRelayRuntimeConfig(ctx, relay, false)
	require.NoError(t, err)
	require.Empty(t, relayConfig.Services)
	relayConfig, err = GetRelayRuntimeConfig(ctx, relay, true)
	require.NoError(t, err)
	require.Len(t, relayConfig.Services, 1)
	require.Equal(t, protocol.ComputeIngressService, relayConfig.Services[0].ServiceType)
	require.Equal(t, bound.ComputeCallKey, relayConfig.Services[0].ComputeCallKey)
	project := model.ComputeProject{Name: "Function", ReleaseSequence: 1}
	require.NoError(t, db.Create(&project).Error)
	deployment := model.ComputeDeployment{ProjectID: project.ID, ExecutorNodeID: node.ID}
	require.NoError(t, db.Create(&deployment).Error)
	require.NoError(t, db.Model(&project).Update("active_deployment_id", deployment.ID).Error)
	readyUntil := time.Now().Add(20 * time.Second)
	require.NoError(t, db.Create(&model.ComputePreparation{DeploymentID: deployment.ID, ExecutorNodeID: node.ID, ReadyUntil: &readyUntil}).Error)
	require.NoError(t, db.Create(&model.ProxyRoute{UpstreamType: "compute", ComputeProjectID: &project.ID}).Error)
	proof := protocol.RelayVerifiedAttachment{ConnectorID: req.ConnectorID, ServiceName: grant.Attachments[0].ServiceName}
	connectorHeartbeat := protocol.TunnelConnectorHeartbeatPayload{ConnectorID: req.ConnectorID, Capabilities: caps, AppliedRevision: tun.ConfigRevision}
	requireRoutes := func(count int) []protocol.ComputeRemoteRoute {
		t.Helper()
		routes, routeErr := BuildComputeRoutes(ctx, &edge)
		require.NoError(t, routeErr)
		require.Len(t, routes, count)
		return routes
	}
	hb.VerifiedAttachments = []protocol.RelayVerifiedAttachment{{ConnectorID: proof.ConnectorID, ServiceName: "stale-service"}}
	_, err = HeartbeatRelay(ctx, relay, hb, "127.0.0.1")
	require.NoError(t, err)
	_, err = HeartbeatConnector(ctx, tun, connectorHeartbeat, "")
	require.NoError(t, err)
	requireRoutes(0)
	hb.VerifiedAttachments = []protocol.RelayVerifiedAttachment{proof}
	_, err = HeartbeatRelay(ctx, relay, hb, "127.0.0.1")
	require.NoError(t, err)
	route := requireRoutes(1)[0]
	require.Equal(t, deployment.ID, route.DeploymentID)
	require.Len(t, route.Replicas, 1)
	require.Len(t, route.Replicas[0].Paths, 1)
	path := route.Replicas[0].Paths[0]
	require.Equal(t, endpoint, path.URL)
	require.LessOrEqual(t, path.ExpiresAt, readyUntil.Unix())
	msg, encodedSignature, ok := strings.Cut(path.Grant, ".")
	require.True(t, ok)
	require.Equal(t, fmt.Sprintf("of-compute-v1:%d:%d:%d:%d", tun.ID, deployment.ID, edge.ID, path.ExpiresAt), msg)
	publicKey, err := base64.RawURLEncoding.DecodeString(bound.ComputeCallKey)
	require.NoError(t, err)
	signature, err := base64.RawURLEncoding.DecodeString(encodedSignature)
	require.NoError(t, err)
	require.True(t, ed25519.Verify(publicKey, []byte(msg), signature))
	probe, encodedSignature, ok := strings.Cut(path.ProbeGrant, ".")
	require.True(t, ok)
	require.Equal(t, fmt.Sprintf("of-compute-probe-v1:%d:%d:%d:%d", tun.ID, deployment.ID, edge.ID, path.ExpiresAt), probe)
	signature, err = base64.RawURLEncoding.DecodeString(encodedSignature)
	require.NoError(t, err)
	require.True(t, ed25519.Verify(publicKey, []byte(probe), signature))
	ordinary, err := BuildEdgeTunnelRouting(ctx, &edge)
	require.NoError(t, err)
	require.Empty(t, ordinary.Tunnels)
	backup := model.OpenFlareNode{NodeID: "private-backup", NodeType: model.OpenFlareComputeNodeType, Engine: "pingora"}
	require.NoError(t, db.Create(&backup).Error)
	backupBound, err := CreateTunnel(ctx, TunnelInput{Name: "Backup", ComputeNodeID: &backup.ID})
	require.NoError(t, err)
	backupTunnel, err := AuthenticateTunnelToken(ctx, backupBound.AccessToken)
	require.NoError(t, err)
	req.ConnectorID = "backup-connector"
	backupGrant, err := NegotiateConnectorAttachments(ctx, backupTunnel, req, "")
	require.NoError(t, err)
	_, err = HeartbeatConnector(ctx, backupTunnel, protocol.TunnelConnectorHeartbeatPayload{
		ConnectorID: req.ConnectorID, Capabilities: caps, AppliedRevision: backupTunnel.ConfigRevision,
	}, "")
	require.NoError(t, err)
	hb.VerifiedAttachments = append(hb.VerifiedAttachments, protocol.RelayVerifiedAttachment{
		ConnectorID: req.ConnectorID, ServiceName: backupGrant.Attachments[0].ServiceName,
	})
	_, err = HeartbeatRelay(ctx, relay, hb, "127.0.0.1")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.ComputePreparation{DeploymentID: deployment.ID, ExecutorNodeID: backup.ID, ReadyUntil: &readyUntil}).Error)
	route = requireRoutes(1)[0]
	require.Len(t, route.Replicas, 2)
	require.Equal(t, tun.ID, route.Replicas[0].Paths[0].TunnelID)
	alternate := route.Replicas[1]
	require.Equal(t, backup.ID, alternate.NodeID)
	require.Len(t, alternate.Paths, 1)
	backupPath := alternate.Paths[0]
	require.Equal(t, backupTunnel.ID, backupPath.TunnelID)
	require.Equal(t, path.RelayID, backupPath.RelayID)
	msg, encodedSignature, ok = strings.Cut(backupPath.Grant, ".")
	require.True(t, ok)
	require.Equal(t, fmt.Sprintf("of-compute-v1:%d:%d:%d:%d", backupTunnel.ID, deployment.ID, edge.ID, backupPath.ExpiresAt), msg)
	backupKey, err := base64.RawURLEncoding.DecodeString(backupBound.ComputeCallKey)
	require.NoError(t, err)
	signature, err = base64.RawURLEncoding.DecodeString(encodedSignature)
	require.NoError(t, err)
	require.True(t, ed25519.Verify(backupKey, []byte(msg), signature))
	require.False(t, ed25519.Verify(publicKey, []byte(msg), signature))
	_, err = UpdateTunnel(ctx, tun.ID, TunnelInput{Name: tun.Name})
	require.NoError(t, err)
	route = requireRoutes(1)[0]
	require.Len(t, route.Replicas, 1)
	require.Equal(t, backupTunnel.ID, route.Replicas[0].Paths[0].TunnelID)

	direct := model.OpenFlareNode{
		NodeID: "edge-with-compute", NodeType: "edge_node", Engine: "pingora",
		ComputeDirectURL: "https://direct.example.com", CapabilitiesJSON: `["compute_direct_v1"]`,
		AccessToken: "direct-compute-test-token",
	}
	require.NoError(t, db.Create(&direct).Error)
	require.NoError(t, db.Create(&model.ComputePreparation{DeploymentID: deployment.ID, ExecutorNodeID: direct.ID, ReadyUntil: &readyUntil}).Error)
	route = requireRoutes(1)[0]
	require.Len(t, route.Replicas, 2)
	directPath := route.Replicas[1].Paths[0]
	require.Equal(t, direct.ID, route.Replicas[1].NodeID)
	require.Equal(t, direct.ComputeDirectURL, directPath.URL)
	require.Zero(t, directPath.TunnelID)
	require.Empty(t, directPath.RelaySecret)
	message, signed, ok := strings.Cut(directPath.Grant, ".")
	require.True(t, ok)
	require.Equal(t, fmt.Sprintf("of-compute-direct-v1:%d:%d:%d:%d", direct.ID, deployment.ID, edge.ID, directPath.ExpiresAt), message)
	signature, err = base64.RawURLEncoding.DecodeString(signed)
	require.NoError(t, err)
	directKey := protocol.DirectComputeSigningKey(direct.AccessToken).Public().(ed25519.PublicKey)
	require.True(t, ed25519.Verify(directKey, []byte(message), signature))
	capacity, err := json.Marshal(model.ComputeCapacity{
		Architecture: "aarch64", AffinityCores: 1, EffectiveCPUMillis: 1000,
		MemoryLimitBytes: 128 << 20, InvocationSlots: 1, DeploymentSlots: 2,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&direct).Updates(map[string]any{"compute_capacity_at": time.Now().UTC(), "compute_capacity_json": string(capacity)}).Error)
	require.Greater(t, requireRoutes(1)[0].Replicas[1].BusyUntil, time.Now().Unix())
	require.NoError(t, db.Model(&direct).Update("compute_capacity_at", time.Now().Add(-time.Minute)).Error)
	require.Zero(t, requireRoutes(1)[0].Replicas[1].BusyUntil)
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
