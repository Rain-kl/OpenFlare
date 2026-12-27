// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	gorillaws "github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockQualityProvider struct{}

func (mockQualityProvider) Name() string       { return "mock_oracle" }
func (mockQualityProvider) Generation() uint64 { return 7 }
func (m mockQualityProvider) EvaluateNode(_ context.Context, nodeID string, client qualityapi.ClientProfile) qualityapi.NodeLinkQuality {
	if nodeID == "edge-fast" {
		return qualityapi.NodeLinkQuality{
			NodeID: nodeID, EffectiveRTTMs: 14, RTTP95Ms: 20, Confidence: 0.95, QualityScore: 93,
			SourceTier: qualityapi.SourceTierMeasuredRegion,
		}
	}
	return qualityapi.NodeLinkQuality{
		NodeID: nodeID, EffectiveRTTMs: 95, RTTP95Ms: 120, LossRate: 0.02, Confidence: 0.8, QualityScore: 62,
		SourceTier: qualityapi.SourceTierMeasuredCountry,
	}
}
func (m mockQualityProvider) EvaluateNodes(ctx context.Context, nodeIDs []string, client qualityapi.ClientProfile) map[string]qualityapi.NodeLinkQuality {
	out := make(map[string]qualityapi.NodeLinkQuality, len(nodeIDs))
	for _, id := range nodeIDs {
		out[id] = m.EvaluateNode(ctx, id, client)
	}
	return out
}
func (mockQualityProvider) ExportSnapshot(_ context.Context, _ []string) (*qualityapi.CompactQualitySnapshot, error) {
	return &qualityapi.CompactQualitySnapshot{
		SchemaVersion: qualityapi.CompactSnapshotSchemaVersion,
		Generation:    7,
		GeneratedAt:   time.Now().UTC(),
		ProviderName:  "mock_oracle",
		Entries: []qualityapi.CompactQualityEntry{
			{NodeID: "edge-fast", ClientASN: 4134, ClientCountry: "CN", IPFamily: "ipv4", Level: "country", EffectiveRTTMs: 14, RTTP95Ms: 20, Confidence: 0.95, SourceTier: qualityapi.SourceTierMeasuredCountry},
		},
		NodeDefaults: map[string]qualityapi.CompactNodePrior{},
	}, nil
}

func setupSmartDNSTestDB(t *testing.T) func() {
	t.Helper()
	testdb.OpenMigratedSQLite(t)
	testhelper.SetupLogStoresForTest(t)
	qualityapi.RegisterDefault(mockQualityProvider{})
	defaultSnapshotManager = publication.NewDNSSnapshotManager(snapshotSettings, lookupNodeCountry)

	return func() {
		qualityapi.RegisterDefault(nil)
		defaultSnapshotManager = publication.NewDNSSnapshotManager(snapshotSettings, lookupNodeCountry)
	}
}

func TestSimulatorSettingsInstancesAndOverviewLifecycle(t *testing.T) {
	cleanup := setupSmartDNSTestDB(t)
	defer cleanup()
	ctx := context.Background()

	baseActivePolicies, err := cpdns.CountActivePolicies(ctx)
	require.NoError(t, err)

	// Seed two nodes + default policy.
	now := time.Now().UTC()
	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID: "edge-fast", Name: "HK Fast", IP: "203.0.113.10", Status: "online", NodeType: "edge_node", LastSeenAt: &now, CapacityWeight: 120,
	}))
	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID: "edge-slow", Name: "US Slow", IP: "198.51.100.20", Status: "online", NodeType: "edge_node", LastSeenAt: &now, CapacityWeight: 100,
	}))

	del := "edge.example.com"
	savedSettings, err := SaveSettings(ctx, SettingsInput{
		DelegationDomain: &del,
		NSHosts:          []string{"ns1.edge.example.com", "ns2.edge.example.com"},
	})
	require.NoError(t, err)
	assert.Equal(t, "edge.example.com", savedSettings.DelegationDomain)
	assert.NotEmpty(t, savedSettings.DiscoveryToken)

	// Delegation lookup verification using injected resolver mock.
	origLookup := lookupNSRecords
	lookupNSRecords = func(_ context.Context, domain string) ([]string, error) {
		assert.Equal(t, "edge.example.com", domain)
		return []string{"ns1.edge.example.com", "ns2.edge.example.com"}, nil
	}
	t.Cleanup(func() { lookupNSRecords = origLookup })

	verifyRes, err := VerifyDelegation(ctx, "")
	require.NoError(t, err)
	assert.True(t, verifyRes.Verified)
	assert.Empty(t, verifyRes.MissingNSHosts)

	// Policy creation + default toggle.
	p, err := cpdns.CreatePolicy(ctx, cpdns.PolicyInput{
		Name:             "Smart Default",
		StrategyType:     model.DNSPolicyStrategySmart,
		ScopeType:        model.DNSPolicyScopeAll,
		FallbackStrategy: model.DNSPolicyFallbackLoadBalance,
		TTL:              60,
		MaxAnswers:       1,
		IsDefault:        new(true),
		Config:           cpdns.DefaultPolicyConfig(model.DNSPolicyStrategySmart),
	}, CheckAliasPublication)
	require.NoError(t, err)
	assert.True(t, p.IsDefault)

	// Force snapshot rebuild.
	_, err = defaultSnapshotManager.Build(ctx)
	require.NoError(t, err)

	// Without a connected openflare-dns instance, simulation returns 503.
	_, err = SimulateResolution(ctx, SimulateInput{
		Domain:   "web.example.com",
		QType:    "A",
		ClientIP: "113.108.10.5",
	})
	var le *logicError
	require.True(t, errors.As(err, &le))
	assert.Equal(t, http.StatusServiceUnavailable, le.StatusCode())

	// Standalone instance CRUD + heartbeat + overview metrics.
	inst, err := cpdns.CreateInstance(ctx, cpdns.InstanceInput{
		Name:       "HK Standalone DNS",
		PublicAddr: "203.0.113.53",
		ListenAddr: ":53",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, inst.AccessToken)
	assert.Contains(t, inst.InstallCommand, inst.InstanceID)

	rawInst, err := cpdns.AuthenticateInstance(ctx, inst.AccessToken)
	require.NoError(t, err)
	hbResp, err := RecordDNSHeartbeat(ctx, rawInst, protocol.DNSHeartbeatRequest{
		Version:         "0.2.0",
		SnapshotVersion: 1,
		QPS:             1500,
		P50Ms:           0.3,
		P95Ms:           0.9,
		P99Ms:           1.8,
		QueriesTotal:    15000,
		QueriesSuccess:  14980,
		CacheHitRatio:   0.94,
	})
	require.NoError(t, err)
	assert.True(t, hbResp.OK)

	overview, err := GetOverview(ctx, "", "1h")
	require.NoError(t, err)
	assert.Equal(t, 1, overview.OnlineInstances)
	assert.InDelta(t, 1500.0, overview.TotalQPS, 0.1)
	assert.Equal(t, baseActivePolicies+1, overview.ActivePolicies)

	// Verify metric row landed in test logstore.
	var metricsCount int64
	require.NoError(t, db.DB(ctx).Model(&analyticsmodel.DNSMetricSnapshot{}).Count(&metricsCount).Error)
	assert.EqualValues(t, 1, metricsCount)

	// Quarantine & rotate token & delete.
	qInst, err := cpdns.QuarantineInstance(ctx, inst.ID, "maintenance")
	require.NoError(t, err)
	assert.Equal(t, model.DNSInstanceStatusQuarantined, qInst.Status)
	uInst, err := cpdns.UnquarantineInstance(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.DNSInstanceStatusOffline, uInst.Status)

	require.NoError(t, cpdns.DeleteInstance(ctx, inst.ID))
}

func TestSimulateResolutionDelegatesOverWebSocket(t *testing.T) {
	cleanup := setupSmartDNSTestDB(t)
	defer cleanup()
	ctx := context.Background()

	policy, err := cpdns.CreatePolicy(ctx, cpdns.PolicyInput{
		Name:             "Explicit Policy",
		StrategyType:     model.DNSPolicyStrategySmart,
		ScopeType:        model.DNSPolicyScopeAll,
		FallbackStrategy: model.DNSPolicyFallbackLoadBalance,
		TTL:              60,
		MaxAnswers:       1,
		IsDefault:        new(true),
		Config:           cpdns.DefaultPolicyConfig(model.DNSPolicyStrategySmart),
	}, CheckAliasPublication)
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/ws", func(c *gin.Context) {
		websocket.ServeDNSInstance(c, "dns-sim-test")
	})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, resp, err := gorillaws.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	defer func() { _ = conn.Close() }()

	require.Eventually(t, func() bool {
		return websocket.IsDNSInstanceConnected("dns-sim-test")
	}, 2*time.Second, 10*time.Millisecond)

	done := make(chan struct{})
	go func() {
		defer close(done)
		var msg websocket.Message
		if err := conn.ReadJSON(&msg); err != nil {
			return
		}
		assert.Equal(t, protocol.DNSWSMessageTypeSimulateRequest, msg.Type)
		raw, err := json.Marshal(msg.Payload)
		if err != nil {
			return
		}
		var req protocol.DNSSimulateRequestPayload
		if err := json.Unmarshal(raw, &req); err != nil {
			return
		}
		assert.Equal(t, "web.example.com", req.Domain)
		require.NotNil(t, req.Policy)
		assert.Equal(t, policy.ID, req.Policy.ID)
		_ = conn.WriteJSON(websocket.Message{
			Type: protocol.DNSWSMessageTypeSimulateResponse,
			Payload: protocol.DNSSimulateResponsePayload{
				RequestID: req.RequestID,
				Result: &protocol.DNSSimulateResult{
					Domain: req.Domain,
					QType:  req.QType,
					Client: protocol.DNSSimulateClient{ClientIP: req.ClientIP, ClientPrefix: "113.108.10.0/24", IPFamily: "ipv4", GeoSource: "unknown"},
					Selection: protocol.DNSSelectionResult{
						PolicyID:   policy.ID,
						PolicyName: policy.Name,
						Mode:       model.DNSPolicyStrategySmart,
						TTL:        60,
						Answers:    []protocol.DNSSelectedAnswer{{NodeID: "edge-fast", Name: "HK Fast", IP: "203.0.113.10", Score: 0.9}},
					},
				},
			},
		})
	}()

	res, err := SimulateResolution(ctx, SimulateInput{
		Domain:   "web.example.com",
		QType:    "A",
		ClientIP: "113.108.10.5",
		PolicyID: &policy.ID,
	})
	require.NoError(t, err)
	<-done
	require.Len(t, res.Selection.Answers, 1)
	assert.Equal(t, "edge-fast", res.Selection.Answers[0].NodeID)
	assert.Equal(t, "113.108.10.0/24", res.Client.ClientPrefix)
}

func TestSnapshotOmitsQualityWhenFallbackProviderActive(t *testing.T) {
	cleanup := setupSmartDNSTestDB(t)
	defer cleanup()
	qualityapi.RegisterDefault(qualityapi.FallbackProvider{})

	ctx := context.Background()
	now := time.Now().UTC()
	hkLat, hkLon := 22.3193, 114.1694
	usLat, usLon := 37.7749, -122.4194
	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID: "hk-near", Name: "HK Near", IP: "203.0.113.10", Status: "online", NodeType: "edge_node",
		LastSeenAt: &now, CapacityWeight: 120, GeoLatitude: &hkLat, GeoLongitude: &hkLon,
	}))
	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID: "edge-fast", Name: "US Fast RTT Loaded", IP: "198.51.100.20", Status: "online", NodeType: "edge_node", OwnerUserID: 10,
		LastSeenAt: &now, CapacityWeight: 80, GeoLatitude: &usLat, GeoLongitude: &usLon, EdgeConnections: 250,
	}))
	require.NoError(t, db.DB(ctx).Create(&model.OpenFlareMetricSnapshot{
		NodeID: "edge-fast", CPUUsagePercent: 88, TCPConnections: 300, CapturedAt: now,
	}).Error)

	globalTag := fixtures.OpenFlareNodeTag{Name: "Legacy", Slug: "legacy", DefaultWeight: 2}
	ownerTag := fixtures.OpenFlareNodeTag{Name: "Region", Slug: "region", OwnerUserID: 10}
	foreignTag := fixtures.OpenFlareNodeTag{Name: "Foreign", Slug: "foreign", OwnerUserID: 20}
	require.NoError(t, db.DB(ctx).Create([]*fixtures.OpenFlareNodeTag{&globalTag, &ownerTag, &foreignTag}).Error)
	override := 3.0
	require.NoError(t, db.DB(ctx).Create([]fixtures.OpenFlareNodeTagBinding{
		{NodeID: "edge-fast", TagID: globalTag.ID},
		{NodeID: "edge-fast", TagID: ownerTag.ID, WeightOverride: &override},
		{NodeID: "edge-fast", TagID: foreignTag.ID},
	}).Error)

	bundle, err := defaultSnapshotManager.Build(ctx)
	require.NoError(t, err)
	require.NotNil(t, bundle.Envelope.Quality)
	assert.Empty(t, bundle.Envelope.Quality.Entries)
	assert.Empty(t, bundle.Envelope.Quality.NodeDefaults)

	require.Len(t, bundle.Envelope.Nodes, 2)
	loaded := bundle.Envelope.Nodes[0]
	require.Equal(t, "edge-fast", loaded.NodeID)
	assert.Equal(t, 88.0, loaded.CPUUsagePercent)
	assert.Equal(t, int64(300), loaded.ActiveConnections)
	assert.Equal(t, []protocol.DNSSnapshotTag{
		{Slug: "legacy", Name: "Legacy", EffectiveWeight: 2},
		{Slug: fmt.Sprintf("tag:%d", ownerTag.ID), Name: "Region", EffectiveWeight: 3},
	}, loaded.Tags)
}

func TestCNAMEPublicationRequiresCompatibleWorkers(t *testing.T) {
	defer setupSmartDNSTestDB(t)()
	ctx := t.Context()
	worker, err := cpdns.CreateInstance(ctx, cpdns.InstanceInput{Name: "authority", ListenAddr: ":53"})
	require.NoError(t, err)
	target := "cdn.example.net"
	input := cpdns.PolicyInput{Name: "CDN", StrategyType: "custom", Enabled: new(false), Config: cpdns.PolicyConfig{Graph: &cpdns.FlowGraph{
		Nodes: []cpdns.FlowNode{{ID: "in", Type: "input"}, {ID: "alias", Type: "action", Data: cpdns.FlowNodeData{TargetCNAME: &target}}, {ID: "out", Type: "output"}},
		Edges: []cpdns.FlowEdge{{Source: "in", Target: "alias"}, {Source: "alias", Target: "out"}},
	}}}
	draft, err := cpdns.CreatePolicy(ctx, input, CheckAliasPublication)
	require.NoError(t, err)
	require.ErrorContains(t, cpdns.SetDefaultPolicy(ctx, draft.ID, CheckAliasPublication), worker.InstanceID)
	input.Enabled = new(true)
	_, err = cpdns.UpdatePolicy(ctx, draft.ID, input, CheckAliasPublication)
	require.ErrorContains(t, err, worker.InstanceID)
	saved, err := cpdns.GetPolicy(ctx, draft.ID)
	require.NoError(t, err)
	require.False(t, saved.Enabled)
	before, err := defaultSnapshotManager.Build(ctx)
	require.NoError(t, err)
	require.False(t, before.RequiresCNAME)
	require.NotContains(t, string(before.JSONBytes), target)
	require.Equal(t, draft.Revision, saved.Revision)

	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/ws", func(c *gin.Context) { websocket.ServeDNSInstance(c, worker.InstanceID) })
	router.GET("/snapshot", AgentPullSnapshotHandler)
	srv := httptest.NewServer(router)
	defer srv.Close()
	conn, resp, err := gorillaws.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", http.Header{"X-Dns-Features": {"cname"}})
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	defer conn.Close()
	require.Eventually(t, func() bool { return websocket.DNSInstanceSupportsAliases(worker.InstanceID) }, time.Second, 10*time.Millisecond)
	_, err = cpdns.UpdatePolicy(ctx, draft.ID, input, CheckAliasPublication)
	require.NoError(t, err)
	bundle, err := defaultSnapshotManager.Build(ctx)
	require.NoError(t, err)
	require.True(t, bundle.RequiresCNAME)
	for _, supported := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/snapshot", nil)
		if supported {
			req.Header.Set("X-DNS-Features", "cname")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if supported {
			require.Equal(t, http.StatusOK, w.Code)
			require.Contains(t, w.Body.String(), target)
		} else {
			require.Equal(t, http.StatusConflict, w.Code)
			require.NotContains(t, w.Body.String(), target)
		}
	}
}
