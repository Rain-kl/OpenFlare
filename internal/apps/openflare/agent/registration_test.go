// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/require"
)

func TestPrivateComputeAgentReceivesOnlyAssignedDeployments(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	conn := db.DB(ctx)
	require.NoError(t, conn.AutoMigrate(&model.ComputeTarget{}, &model.ComputeTargetNode{}, &model.OpenFlareNodeTag{}, &model.OpenFlareNodeTagBinding{}, &model.ComputeProject{}, &model.ComputeDeployment{}, &model.ComputePreparation{},
		&model.ComputeEdgeAttachment{}, &model.ComputePathObservation{}, &analytics.ComputeMetricSnapshot{}))
	executor := model.OpenFlareNode{NodeID: "private-executor", Name: "private", Engine: enginePingora,
		OwnerUserID: 1, NodeType: model.OpenFlareComputeNodeType, AccessToken: "fixture-private-agent"}
	edge := model.OpenFlareNode{NodeID: "public-edge", Name: "public", Engine: enginePingora,
		OwnerUserID: 2, NodeType: nodeTypeEdge, AccessToken: "fixture-public-agent"}
	require.NoError(t, repository.CreateOpenFlareNode(ctx, &executor))
	require.NoError(t, repository.CreateOpenFlareNode(ctx, &edge))
	for _, node := range []model.OpenFlareNode{executor, edge} {
		deployment := model.ComputeDeployment{ID: node.ID, ProjectID: node.ID, UploadID: uint64(node.ID)}
		project := model.ComputeProject{ID: node.ID, OwnerUserID: node.OwnerUserID, Name: node.Name, IntentRevision: 1}
		require.NoError(t, conn.Create(&project).Error)
		require.NoError(t, conn.Create(&deployment).Error)
		require.NoError(t, conn.Create(&model.ComputeTarget{ProjectID: project.ID, RegionID: 0, DeploymentID: deployment.ID, Revision: 1}).Error)
		require.NoError(t, conn.Create(&model.ComputePreparation{DeploymentID: deployment.ID, ExecutorNodeID: node.ID, RegionID: 0, Revision: 1}).Error)
	}
	router := testhelper.NewTestGinEngine()
	router.POST("/compute/heartbeat", ComputeAuth(), ComputeHeartbeatHandler)
	router.GET("/compute/assignments", ComputeAuth(), PullComputeAssignmentsHandler)
	router.GET("/config/pull", Auth(), PullConfigHandler)
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(agentTokenHeader, token)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	capacity := model.ComputeCapacity{
		Architecture: "aarch64", Runtime: computepackage.RuntimeWASIHTTP,
		AffinityCores: 4, EffectiveCPUMillis: 500,
		MemoryLimitBytes: 512 << 20, MemoryAvailableBytes: 384 << 20,
		InvocationSlots: 4, FreeInvocationSlots: 3, DeploymentSlots: 4, FreeDeploymentSlots: 2,
		Benchmark: &model.ComputeBenchmark{
			Profile:         "coremark-v1.01-wasi-sdk34-wasmtime48.0.10-cranelift-fuel-v1",
			ComponentSHA256: "6bd5c7841a17844a35a95b17726c49999bd200b53e94a72b9054840fbfc4caf0",
			Architecture:    "aarch64", AffinityCores: 4, EffectiveCPUMillis: 500,
			IterationsPerSecond: 12345, PerformanceSeconds: 10.5, ValidationSeconds: 14.3,
			CompileMillis: 123, MeasuredAtUnix: time.Now().Unix(),
		},
	}
	var recorded []analytics.ComputeMetricSnapshot
	logstore.SetObservabilityHooks(logstore.ObservabilityHooks{
		QueueComputeMetricSnapshot: func(row analytics.ComputeMetricSnapshot) { recorded = append(recorded, row) },
	})
	t.Cleanup(func() { logstore.SetObservabilityHooks(logstore.ObservabilityHooks{}) })
	metricsBody := computeHeartbeatInput{Version: "test", ConfigSyncVersion: 1, ComputeCapacity: &capacity,
		ComputeMetrics: []analytics.ComputeExecutionSample{
			{DeploymentID: executor.ID, Executions: 3, Failures: 1, CPUMicros: 500, ElapsedMicros: 2500},
			{DeploymentID: edge.ID, Executions: 100, ElapsedMicros: 100_000},
		},
	}
	report, err := json.Marshal(metricsBody)
	require.NoError(t, err)
	metricHeartbeat := request(http.MethodPost, "/compute/heartbeat", executor.AccessToken, string(report))
	require.Equal(t, http.StatusOK, metricHeartbeat.Code, metricHeartbeat.Body.String())
	require.Len(t, recorded, 1)
	require.Equal(t, executor.ID, recorded[0].ProjectID)
	require.Equal(t, executor.NodeID, recorded[0].NodeID)
	store, err := logstore.Active(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Observability.BatchInsertComputeMetricSnapshots(ctx, recorded))
	buckets, err := store.Observability.ComputeMetricBuckets(ctx, analytics.ComputeMetricQuery{
		ProjectID: executor.ID, DeploymentID: executor.ID, NodeID: executor.NodeID,
		Since: time.Now().Add(-time.Hour), BucketSeconds: 300,
	})
	require.NoError(t, err)
	require.Len(t, buckets, 1)
	require.EqualValues(t, 3, buckets[0].Executions)
	require.EqualValues(t, 500, buckets[0].CPUMicros)
	withCapacity := func(sample model.ComputeCapacity) string {
		body, err := json.Marshal(computeHeartbeatInput{Version: "test", ConfigSyncVersion: 1, ComputeCapacity: &sample})
		require.NoError(t, err)
		return string(body)
	}
	heartbeat := request(http.MethodPost, "/compute/heartbeat", executor.AccessToken, withCapacity(capacity))
	require.Equal(t, http.StatusOK, heartbeat.Code, heartbeat.Body.String())
	var envelope struct{ Data protocol.ConfigManifest }
	require.NoError(t, json.Unmarshal(heartbeat.Body.Bytes(), &envelope))
	resource := envelope.Data.Resources[computeKey]
	var assigned []cpcompute.Assignment
	require.NoError(t, json.Unmarshal([]byte(resource.InlineJSON), &assigned))
	require.Len(t, assigned, 1)
	require.Equal(t, executor.ID, assigned[0].ID)
	require.NotContains(t, envelope.Data.Resources, snapshotKey)
	require.NotContains(t, envelope.Data.Resources, ofcNeighborsKey)
	pull := request(http.MethodGet, "/compute/assignments?sha256="+resource.SHA256, executor.AccessToken, "")
	require.Equal(t, http.StatusOK, pull.Code, pull.Body.String())
	require.Equal(t, resource.InlineJSON, pull.Body.String())
	require.Equal(t, http.StatusForbidden, request(http.MethodGet, "/config/pull?key="+snapshotKey+"&sha256="+resource.SHA256, executor.AccessToken, "").Code)
	require.Equal(t, http.StatusForbidden, request(http.MethodPost, "/compute/heartbeat", edge.AccessToken, `{"version":"test","config_sync_version":1}`).Code)
	stored, err := repository.GetOpenFlareNodeByID(ctx, executor.ID)
	require.NoError(t, err)
	require.Equal(t, &capacity, stored.CurrentComputeCapacity(time.Now()))
	require.Nil(t, stored.CurrentComputeCapacity(stored.ComputeCapacityAt.Add(model.ComputeCapacityMaxAge)))
	stale := capacity
	benchmark := *stale.Benchmark
	benchmark.MeasuredAtUnix = time.Now().Add(-8 * 24 * time.Hour).Unix()
	stale.Benchmark = &benchmark
	require.Equal(t, http.StatusOK, request(http.MethodPost, "/compute/heartbeat", executor.AccessToken, withCapacity(stale)).Code)
	stored, err = repository.GetOpenFlareNodeByID(ctx, executor.ID)
	require.NoError(t, err)
	current := stored.CurrentComputeCapacity(time.Now())
	require.NotNil(t, current)
	require.Nil(t, current.Benchmark)
	invalid := capacity
	invalid.MemoryAvailableBytes = capacity.MemoryLimitBytes + 1
	for _, body := range []string{withCapacity(invalid), `{"version":"legacy","config_sync_version":1}`} {
		require.Equal(t, http.StatusOK, request(http.MethodPost, "/compute/heartbeat", executor.AccessToken, body).Code)
		stored, err = repository.GetOpenFlareNodeByID(ctx, executor.ID)
		require.NoError(t, err)
		require.Nil(t, stored.ComputeCapacityAt)
		require.Empty(t, stored.ComputeCapacityJSON)
	}
	stored, err = repository.GetOpenFlareNodeByID(ctx, executor.ID)
	require.NoError(t, err)

	readyFalse := false
	readyTrue := true
	for _, tc := range []struct {
		ready    *bool
		expected string
	}{
		{ready: &readyTrue, expected: "/run/openflare/function.sock"},
		{ready: &readyFalse, expected: ""},
	} {
		sockBody, err := json.Marshal(computeHeartbeatInput{
			Version: "test", ConfigSyncVersion: 1,
			HostFingerprint: "fp-1", InvokeSocketPath: "/run/openflare/function.sock", InvokeSocketReady: tc.ready,
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, request(http.MethodPost, "/compute/heartbeat", executor.AccessToken, string(sockBody)).Code)
		stored, err = repository.GetOpenFlareNodeByID(ctx, executor.ID)
		require.NoError(t, err)
		require.Equal(t, tc.expected, stored.ComputeInvokeSocket)
	}
}

func TestRegisterWithAccessTokenMigratesAnExistingEdge(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	if err := db.DB(ctx).AutoMigrate(&fixtures.ConfigVersion{}); err != nil {
		t.Fatal(err)
	}
	seen := time.Now()
	node := model.OpenFlareNode{
		NodeID: "existing-edge", NodeType: "edge_node", Name: "managed edge", IP: "192.0.2.2",
		IPManualOverride: true, AccessToken: "fixture-credential", Engine: engineOpenResty, LastSeenAt: &seen,
	}
	if err := repository.CreateOpenFlareNode(ctx, &node); err != nil {
		t.Fatal(err)
	}
	pingora := protocol.NodePayload{Engine: enginePingora, ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "192.0.2.3", Version: "test"}
	if _, err := RegisterWithAccessToken(ctx, &node, pingora); err == nil || err.Error() != errPingoraReleaseRequired {
		t.Fatalf("migration without a release: %v", err)
	}
	release := fixtures.ConfigVersion{
		Version: "pingora-test", Engine: enginePingora, IsActive: true,
		SourceVersion: "shared-test", PayloadChecksum: "fixture-digest",
	}
	if err := db.DB(ctx).Create(&release).Error; err != nil {
		t.Fatal(err)
	}
	result, err := RegisterWithAccessToken(ctx, &node, pingora)
	if err != nil || result.NodeID != node.NodeID || result.AccessToken != node.AccessToken {
		t.Fatalf("migration changed identity or failed: %v", err)
	}
	oldAgent := protocol.NodePayload{IP: "192.0.2.2", Version: "legacy"}
	if _, err := HeartbeatNode(ctx, &node, oldAgent); err == nil || err.Error() != errPingoraNodeRequired {
		t.Fatalf("stale OpenResty heartbeat: %v", err)
	}
	if _, err := RegisterWithAccessToken(ctx, &node, oldAgent); err == nil || err.Error() != errPingoraNodeRequired {
		t.Fatalf("OpenResty registration after migration: %v", err)
	}
	stored, err := repository.GetOpenFlareNodeByNodeID(ctx, node.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Engine != enginePingora || stored.ContractVersion != pingora.ContractVersion ||
		stored.Name != node.Name || stored.IP != node.IP || !stored.IPManualOverride || stored.Version != pingora.Version {
		t.Fatal("migration did not preserve node metadata or rejected reports changed the node")
	}
}

func TestDiscoveryRetriesKeepOneIdentityAndPreserveChanges(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	key := strings.Repeat("a1", 32)
	payload := protocol.NodePayload{Engine: enginePingora, ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "10.0.0.8", Version: "test", Name: "edge"}
	first, err := RegisterWithDiscovery(ctx, payload, key)
	if err != nil {
		t.Fatal(err)
	}
	record, err := repository.GetOpenFlareNodeByNodeID(ctx, first.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	require.Equal(t, model.DefaultTunnelIngressPort, record.TunnelIngressPort)
	record.Name = "administrator name"
	record.UpdateRequested = true
	record.TunnelIngressPort = 0
	if err = repository.SaveOpenFlareNode(ctx, record); err != nil {
		t.Fatal(err)
	}
	second, err := RegisterWithDiscovery(ctx, payload, key)
	if err != nil {
		t.Fatal(err)
	}
	if first.NodeID != second.NodeID || first.AccessToken != second.AccessToken {
		t.Errorf("RegisterWithDiscovery(retry) identity = %+v, want original identity", second)
	}
	record, err = repository.GetOpenFlareNodeByNodeID(ctx, first.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if record.Name != "administrator name" || !record.UpdateRequested {
		t.Errorf("RegisterWithDiscovery(retry) overwrote administrator metadata: %+v", record)
	}
	require.Zero(t, record.TunnelIngressPort)
	other, err := RegisterWithDiscovery(ctx, payload, strings.Repeat("b2", 32))
	if err != nil {
		t.Fatal(err)
	}
	if other.NodeID == first.NodeID || other.AccessToken == first.AccessToken {
		t.Error("RegisterWithDiscovery(distinct key, same host/IP) reused identity")
	}
	var count int64
	if err = db.DB(ctx).Model(&model.OpenFlareNode{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("RegisterWithDiscovery(two keys, retry) node count = %d, want 2", count)
	}
}

func TestDiscoveryConcurrentRetriesAndRevokedCredential(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	sqlDB, err := db.DB(ctx).DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	key := strings.Repeat("c3", 32)
	payload := protocol.NodePayload{Engine: enginePingora, ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "10.0.0.8", Version: "test"}
	const attempts = 12
	results := make(chan *protocol.RegisterNodeResponse, attempts)
	errors := make(chan error, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Go(func() {
			result, registrationErr := RegisterWithDiscovery(ctx, payload, key)
			results <- result
			errors <- registrationErr
		})
	}
	wg.Wait()
	close(results)
	close(errors)
	for registrationErr := range errors {
		if registrationErr != nil {
			t.Fatalf("Concurrent RegisterWithDiscovery error = %v", registrationErr)
		}
	}
	var first *protocol.RegisterNodeResponse
	for result := range results {
		if first == nil {
			first = result
		}
		if result.NodeID != first.NodeID || result.AccessToken != first.AccessToken {
			t.Error("Concurrent enrollment returned different identities")
		}
	}
	var count int64
	if err = db.DB(ctx).Model(&model.OpenFlareNode{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("Concurrent enrollment node count = %d, want 1", count)
	}
	record, err := repository.GetOpenFlareNodeByNodeID(ctx, first.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	record.AccessToken = "rotated-by-administrator"
	if err = repository.SaveOpenFlareNode(ctx, record); err != nil {
		t.Fatal(err)
	}
	if result, retryErr := RegisterWithDiscovery(ctx, payload, key); retryErr == nil || result != nil {
		t.Errorf("RegisterWithDiscovery(rotated credential) = %+v, %v; want rejection", result, retryErr)
	}
	for _, invalid := range []string{"short", strings.Repeat("g", 64), first.NodeID} {
		if result, retryErr := RegisterWithDiscovery(ctx, payload, invalid); retryErr == nil || result != nil {
			t.Errorf("RegisterWithDiscovery(invalid/public key) = %+v, %v; want rejection", result, retryErr)
		}
	}
}

func TestEdgeHeartbeatDeliversAndAcknowledgesUpdates(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	if err := db.DB(ctx).AutoMigrate(&model.ComputeTarget{}, &model.ComputeTargetNode{}, &model.OpenFlareNodeTag{}, &model.OpenFlareNodeTagBinding{}, &model.ComputeProject{}, &model.ComputeDeployment{}, &model.ComputePreparation{}); err != nil {
		t.Fatal(err)
	}
	record := &model.OpenFlareNode{
		NodeID: "update-edge", Name: "edge", Engine: enginePingora, AccessToken: "update-token",
	}
	if err := repository.CreateOpenFlareNode(ctx, record); err != nil {
		t.Fatal(err)
	}
	payload := protocol.NodePayload{
		Engine: enginePingora, ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: protocol.EdgeConfigSyncVersion,
		IP: "192.0.2.100", Version: "0.1.0", EdgeUpdateSupported: true,
	}
	stale := *record
	if err := repository.UpdateOpenFlareNodeColumns(ctx, record, map[string]any{
		"auto_update_enabled": true, "update_requested": true, "update_tag": "edge-v0.2.0",
	}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		version string
		ready   bool
		tag     string
	}{
		{"0.1.0", true, "edge-v0.2.0"},
		{"0.2.0", false, "edge-v0.2.0"},
		{"0.2.0", true, ""},
	} {
		payload.Version = step.version
		payload.EdgeUpdateReady = step.ready
		payload.ComputeExecutorSupported = step.version == "0.1.0"
		result, err := HeartbeatNode(ctx, &stale, payload)
		if err != nil {
			t.Fatal(err)
		}
		settings := result.AgentSettings.EdgeUpdate
		if settings == nil || !settings.AutoUpdate || settings.Tag != step.tag {
			t.Fatalf("version %s, ready %t: unexpected settings %+v", step.version, step.ready, settings)
		}
		_, described := result.Config.Resources[computeKey]
		if result.Node.HasCapability(protocol.ComputeExecutorCapability) != payload.ComputeExecutorSupported || described != payload.ComputeExecutorSupported {
			t.Fatalf("unexpected compute capability or manifest resource for version %s", step.version)
		}
	}
	stored, err := repository.GetOpenFlareNodeByID(ctx, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.UpdateRequested || stored.UpdateTag != "" || !stored.HasCapability(model.EdgeUpdateCapability) {
		t.Fatalf("unexpected state after update acknowledgment: %+v", stored)
	}
}
