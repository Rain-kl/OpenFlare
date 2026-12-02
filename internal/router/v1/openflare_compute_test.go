// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package v1

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestComputeReleaseAPI(t *testing.T) {
	router, conn, cleanup := setupAdminMiddlewareTest(t)
	t.Cleanup(cleanup)
	require.NoError(t, conn.AutoMigrate(&model.SystemConfig{}, &model.TaskExecution{}, &model.Upload{}, &model.UploadStat{},
		&model.OpenFlareNode{}, &model.ProxyRoute{}, &model.ComputeTarget{}, &model.OpenFlareNodeTag{}, &model.OpenFlareNodeTagBinding{}, &model.ComputeProject{}, &model.ComputeDeployment{}, &model.ComputePreparation{},
		&model.ComputeRelayAttachment{}, &model.ComputePathObservation{}, &model.Tunnel{}, &model.TunnelRelayPool{}, &model.TunnelRelay{}))
	storage := objectstore.DefaultConfig()
	storage.Local.Root = t.TempDir()
	configJSON, err := json.Marshal(storage)
	require.NoError(t, err)
	require.NoError(t, conn.Create(&model.SystemConfig{Key: model.ConfigKeyStorageConfig, Value: string(configJSON), Type: "system"}).Error)
	objectstore.ResetCache()
	t.Cleanup(objectstore.ResetCache)
	t.Cleanup(repository.ResetSystemConfigRAMCacheForTest)
	registerOpenFlareComputeRoutes(router.Group("/d"))
	registerOpenFlareAgentRoutes(router.Group(""))
	owner := seedUser(t, conn, "compute-admin", true)
	token := seedAccessToken(t, conn, owner, true)
	executor := computeTestNode(t, "executor")
	other := computeTestNode(t, "unassigned")
	executor.OwnerUserID, other.OwnerUserID = owner.ID, owner.ID
	for _, node := range []model.OpenFlareNode{executor, other} {
		require.NoError(t, conn.Create(&node).Error)
		if node.NodeID == executor.NodeID {
			executor = node
		} else {
			other = node
		}
		t.Cleanup(func() { agent.InvalidateNodeAccessTokenCache(node.NodeID) })
	}
	admin := computeTestClient{t: t, router: router, header: "X-Access-Token", token: token}
	node := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: executor.AccessToken}
	outsider := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: other.AccessToken}
	var project model.ComputeProject
	admin.send(http.MethodPost, "/d/compute", "application/json", bytes.NewBufferString(`{"name":"function"}`), http.StatusOK).decode(&project)
	require.NotZero(t, project.ID)
	basePath := fmt.Sprintf("/d/compute/%d", project.ID)
	var loadedProject model.ComputeProject
	admin.send(http.MethodGet, basePath, "", nil, http.StatusOK).decode(&loadedProject)
	require.Equal(t, project.ID, loadedProject.ID)

	const component = "\x00asm\x0d\x00\x01\x00"
	var archive bytes.Buffer
	_, err = computepackage.Build(&archive, bytes.NewBufferString(component))
	require.NoError(t, err)
	admin.upload(basePath, executor.ID, []byte("invalid"), http.StatusBadRequest)
	foreign := computeTestNode(t, "foreign")
	foreign.OwnerUserID = owner.ID + 1
	require.NoError(t, conn.Create(&foreign).Error)
	admin.upload(basePath, foreign.ID, archive.Bytes(), http.StatusBadRequest)
	var first, second model.ComputeDeployment
	admin.upload(basePath, executor.ID, []byte(component), http.StatusOK).decode(&first)
	admin.upload(basePath, executor.ID, archive.Bytes(), http.StatusOK).decode(&second)
	require.Equal(t, "upload", first.Source)
	require.Equal(t, second.PackageSHA256, first.PackageSHA256)
	var history []model.ComputeDeploymentView
	admin.send(http.MethodGet, basePath+"/deployments", "", nil, http.StatusOK).decode(&history)
	require.Len(t, history, 2)
	require.Equal(t, second.ID, history[0].ID)
	require.Equal(t, first.SourceRef, history[1].SourceRef)
	require.Nil(t, history[0].Preparation.ReadyUntil)
	var loadedDeployment model.ComputeDeploymentView
	admin.send(http.MethodGet, fmt.Sprintf("%s/deployments/%d", basePath, first.ID), "", nil, http.StatusOK).decode(&loadedDeployment)
	require.Equal(t, first.PackageSHA256, loadedDeployment.PackageSHA256)
	var stored model.Upload
	require.NoError(t, conn.Where("type = ?", upload.ReservedComputeDeploymentType).First(&stored).Error)
	_, err = upload.Remove(t.Context(), stored.ID)
	require.ErrorIs(t, err, upload.ErrReservedUploadType)

	firstPath := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, first.ID)
	secondPath := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, second.ID)
	admin.release(basePath, "prepare", first.ID, 0, http.StatusOK).decode(&project)
	require.EqualValues(t, 1, project.IntentRevision)
	node.expectAssignments(executor, first.ID)
	outsider.expectAssignments(other)
	outsider.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusNotFound)
	node.send(http.MethodGet, firstPath+"/package?revision=2", "", nil, http.StatusNotFound)
	packageResponse := node.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusOK)
	require.Equal(t, archive.Bytes(), packageResponse.rec.Body.Bytes())
	require.Equal(t, "private, no-store", packageResponse.rec.Header().Get("Cache-Control"))
	// Another controller may still have a positive agent token cache entry after a capability change.
	require.NoError(t, conn.Model(&executor).UpdateColumn("capabilities_json", "[]").Error)
	node.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusForbidden)
	require.NoError(t, conn.Model(&executor).UpdateColumn("capabilities_json", fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability)).Error)
	admin.release(basePath, "activate", first.ID, 1, http.StatusConflict)
	node.post(firstPath+"/claim", `{"revision":1,"previous_attempt":0}`, http.StatusOK)
	node.post(firstPath+"/claim", `{"revision":1,"previous_attempt":1}`, http.StatusOK)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":1,"sequence":1,"ready":true}`, http.StatusConflict)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":2,"ready":false}`, http.StatusOK)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":1,"ready":true}`, http.StatusConflict)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":3,"ready":true}`, http.StatusOK)

	admin.release(basePath, "prepare", second.ID, 1, http.StatusOK)
	admin.release(basePath, "activate", first.ID, 1, http.StatusConflict)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":4,"ready":true}`, http.StatusNotFound)
	node.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusNotFound)
	node.post(secondPath+"/claim", `{"revision":2,"previous_attempt":0}`, http.StatusOK)
	node.post(secondPath+"/readiness", `{"revision":2,"attempt":1,"sequence":1,"ready":true}`, http.StatusOK)
	require.NoError(t, conn.Model(&model.ComputePreparation{}).Where("deployment_id = ?", second.ID).Update("ready_until", time.Now().Add(-time.Second)).Error)
	admin.release(basePath, "activate", second.ID, 2, http.StatusConflict)
	node.post(secondPath+"/readiness", `{"revision":2,"attempt":1,"sequence":2,"ready":true}`, http.StatusOK)
	boundSite := model.ProxyRoute{SiteName: "compute.example", UpstreamType: "compute", ComputeProjectID: &project.ID, Enabled: true}
	require.NoError(t, conn.Create(&boundSite).Error)
	admin.release(basePath, "activate", second.ID, 2, http.StatusConflict)
	now := time.Now().UTC()
	require.NoError(t, conn.Model(&executor).Updates(map[string]any{
		"last_seen_at": now, "compute_direct_url": "http://executor.example.test:8040",
		"capabilities_json": fmt.Sprintf("[%q,%q]", protocol.ComputeExecutorCapability, protocol.ComputeDirectCapability),
	}).Error)
	require.NoError(t, conn.Model(&other).Update("last_seen_at", now).Error)
	admin.release(basePath, "activate", second.ID, 2, http.StatusConflict)
	require.NoError(t, conn.Create(&model.ComputePathObservation{
		ComputeNodeID: executor.ID, EdgeNodeID: other.ID, PathKind: model.ComputePathKindDirect,
		DiagnosticCode: model.ComputeDiagnosticOK, ObservedAt: now,
	}).Error)
	admin.release(basePath, "activate", second.ID, 2, http.StatusOK).decode(&project)
	require.Equal(t, second.ID, *project.ActiveDeploymentID)
	require.EqualValues(t, 1, project.ReleaseSequence)

	admin.release(basePath, "prepare", first.ID, project.IntentRevision, http.StatusOK).decode(&project)
	require.EqualValues(t, 4, project.IntentRevision)
	node.expectAssignments(executor, first.ID, second.ID)
	admin.release(basePath, "activate", first.ID, 4, http.StatusConflict)
	node.post(firstPath+"/claim", `{"revision":4,"previous_attempt":0}`, http.StatusOK)
	node.post(firstPath+"/readiness", `{"revision":4,"attempt":1,"sequence":1,"ready":true}`, http.StatusOK)
	admin.release(basePath, "activate", first.ID, 4, http.StatusOK).decode(&project)
	require.Equal(t, first.ID, *project.ActiveDeploymentID)
	require.EqualValues(t, 2, project.ReleaseSequence)
	node.expectAssignments(executor, first.ID, second.ID)
	node.send(http.MethodGet, secondPath+"/package?revision=2", "", nil, http.StatusOK)
	require.NoError(t, conn.Model(&second).UpdateColumn("draining_until", time.Now().UTC().Add(-time.Second)).Error)
	node.expectAssignments(executor, first.ID)
	admin.release(basePath, "revoke", 0, project.IntentRevision, http.StatusOK).decode(&project)
	require.Nil(t, project.ActiveDeploymentID)
	require.Nil(t, project.PendingDeploymentID)
	node.expectAssignments(executor)
	node.send(http.MethodGet, firstPath+"/package?revision=4", "", nil, http.StatusNotFound)
	t.Run("conditional placement", func(t *testing.T) {
		testComputePlacement(t, conn, admin, node, outsider, executor, other, archive.Bytes())
	})
	t.Run("private replicas", func(t *testing.T) {
		testComputeReplicas(t, conn, admin, owner.ID, archive.Bytes())
	})
	t.Run("regional rollout", func(t *testing.T) {
		testRegionalComputeDeploy(t, conn, admin, owner.ID, archive.Bytes())
	})
}

func testRegionalComputeDeploy(t *testing.T, conn *gorm.DB, admin computeTestClient, ownerID uint64, archive []byte) {
	t.Helper()
	admin.t = t
	region := model.OpenFlareNodeTag{OwnerUserID: ownerID, Kind: model.NodeTagRegion, Name: "West", Slug: "west"}
	require.NoError(t, conn.Create(&region).Error)
	makeExecutor := func(name string, tagged bool) (model.OpenFlareNode, computeTestClient) {
		node := computeTestNode(t, name)
		node.NodeType, node.OwnerUserID = model.OpenFlareComputeNodeType, ownerID
		require.NoError(t, conn.Create(&node).Error)
		if tagged {
			require.NoError(t, conn.Create(&model.OpenFlareNodeTagBinding{NodeID: node.NodeID, TagID: region.ID}).Error)
		}
		t.Cleanup(func() { agent.InvalidateNodeAccessTokenCache(node.NodeID) })
		return node, computeTestClient{t: t, router: admin.router, header: "X-Agent-Token", token: node.AccessToken}
	}
	a, first := makeExecutor("regional-a", true)
	b, second := makeExecutor("regional-b", true)
	main, mainClient := makeExecutor("regional-main", false)
	var project model.ComputeProject
	admin.post("/d/compute", `{"name":"regional"}`, http.StatusOK).decode(&project)
	path := fmt.Sprintf("/d/compute/%d", project.ID)
	var old, next model.ComputeDeployment
	admin.uploadWithSelection(path, "", "", archive, http.StatusOK).decode(&old)
	admin.uploadWithSelection(path, "", "", archive, http.StatusOK).decode(&next)
	deploy := func(id, scope uint, revision uint64, status int) {
		admin.post(path+"/deploy", fmt.Sprintf(`{"deployment_id":%d,"intent_revision":%d,"region_id":%d}`, id, revision, scope), status)
	}
	checkin := func(client computeTestClient) {
		client.post("/agent/compute/heartbeat", fmt.Sprintf(`{"version":"test","config_sync_version":%d}`, protocol.EdgeConfigSyncVersion), http.StatusOK)
	}
	start := func(client computeTestClient, id uint, revision int, ready bool) {
		endpoint := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, id)
		client.post(endpoint+"/claim", fmt.Sprintf(`{"revision":%d,"previous_attempt":0}`, revision), http.StatusOK)
		client.post(endpoint+"/readiness", fmt.Sprintf(`{"revision":%d,"attempt":1,"sequence":1,"ready":%t}`, revision, ready), http.StatusOK)
	}
	deploy(old.ID, region.ID, 0, http.StatusOK)
	deploy(old.ID, region.ID, 0, http.StatusOK)
	deploy(next.ID, region.ID, 0, http.StatusConflict)
	var projects []model.ComputeProject
	admin.send(http.MethodGet, "/d/compute", "", nil, http.StatusOK).decode(&projects)
	require.Equal(t, project.ID, projects[0].ID)
	require.Len(t, projects[0].Targets, 1)
	require.Equal(t, old.ID, projects[0].Targets[0].DeploymentID)
	require.ErrorIs(t, repository.DeleteOpenFlareNodeTag(t.Context(), ownerID, region.ID), repository.ErrNodeRegionInUse)
	_, err := repository.GetOpenFlareNodeTagByID(t.Context(), ownerID, region.ID)
	require.NoError(t, err)
	admin.release(path, "prepare", old.ID, 1, http.StatusConflict)
	require.NoError(t, conn.Create(&model.ProxyRoute{SiteName: "regional.example", UpstreamType: "compute", Enabled: true,
		ComputeProjectID: &project.ID, ComputeRegionID: region.ID}).Error)
	checkin(first)
	checkin(second)
	checkin(mainClient)
	mainClient.expectAssignments(main)
	start(first, old.ID, 1, true)
	start(second, old.ID, 1, true)
	deploy(next.ID, region.ID, 1, http.StatusOK)
	checkin(first)
	checkin(second)
	start(first, next.ID, 2, true)
	start(second, next.ID, 2, false)
	_, serving, err := repository.ListRollingComputeRouting(t.Context(), ownerID, time.Now().UTC())
	require.NoError(t, err)
	require.Len(t, serving, 2)
	require.Equal(t, a.ID, serving[0].NodeID)
	require.Equal(t, next.ID, serving[0].DeploymentID)
	require.Equal(t, b.ID, serving[1].NodeID)
	require.Equal(t, old.ID, serving[1].DeploymentID)
	first.expectAssignments(a, old.ID, next.ID)
	require.NoError(t, conn.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", old.ID, a.ID).
		UpdateColumn("retire_at", time.Now().UTC().Add(-time.Second)).Error)
	first.expectAssignments(a, next.ID)
	second.expectAssignments(b, old.ID, next.ID)
	deploy(old.ID, region.ID, 2, http.StatusOK)
	checkin(second)
	second.expectAssignments(b, old.ID)
	_, serving, err = repository.ListRollingComputeRouting(t.Context(), ownerID, time.Now().UTC())
	require.NoError(t, err)
	require.Len(t, serving, 2)
	require.Equal(t, old.ID, serving[1].DeploymentID)
	deploy(old.ID, 0, 3, http.StatusOK)
	checkin(mainClient)
	mainClient.expectAssignments(main, old.ID)
	first.expectAssignments(a, next.ID)
}

func testComputeReplicas(t *testing.T, conn *gorm.DB, admin computeTestClient, ownerID uint64, archive []byte) {
	t.Helper()
	admin.t = t
	pool := model.TunnelRelayPool{PoolKey: "private-replicas", Name: "Private replicas"}
	require.NoError(t, conn.Create(&pool).Error)
	relay := model.TunnelRelay{RelayID: "private-replicas-relay", PoolID: pool.ID, Name: "Private Relay", PublicAddr: "198.51.100.20"}
	require.NoError(t, conn.Create(&relay).Error)
	createExecutor := func(name, group string) (model.OpenFlareNode, computeTestClient) {
		node := computeTestNode(t, name)
		node.OwnerUserID = ownerID
		node.NodeType, node.NetworkGroup = model.OpenFlareComputeNodeType, group
		node.ComputeConnectionMode, node.ComputeRelayPoolID = model.ComputePathKindRelay, pool.ID
		node.ComputeInvokeSocket = "/run/openflare-compute/" + name + ".sock"
		require.NoError(t, conn.Create(&node).Error)
		t.Cleanup(func() { agent.InvalidateNodeAccessTokenCache(node.NodeID) })
		require.NoError(t, conn.Create(&model.ComputeRelayAttachment{
			ComputeNodeID:  node.ID,
			RelayID:        relay.ID,
			ServiceName:    fmt.Sprintf("compute_node_%d", node.ID),
			Transport:      model.TunnelTransportNoise,
			SessionToken:   "cmp_test_" + name,
			LeaseExpiresAt: time.Now().UTC().Add(3 * time.Minute),
		}).Error)
		client := computeTestClient{t: t, router: admin.router, header: "X-Agent-Token", token: node.AccessToken}
		client.post("/agent/compute/heartbeat", fmt.Sprintf(`{"version":"test","config_sync_version":%d,
			"compute_capacity":{"architecture":"aarch64","runtime":%q,"affinity_cores":2,"effective_cpu_millis":1000,
			"memory_limit_bytes":536870912,"memory_available_bytes":402653184,"invocation_slots":1,
			"free_invocation_slots":1,"deployment_slots":2,"free_deployment_slots":2}}`, protocol.EdgeConfigSyncVersion, computepackage.RuntimeWASIHTTP), http.StatusOK)
		return node, client
	}
	first, primary := createExecutor("private-a", "west")
	_, spare := createExecutor("private-b", "west")
	third, backup := createExecutor("private-c", "east")
	newProject := func(name string) (model.ComputeProject, string) {
		var project model.ComputeProject
		admin.post("/d/compute", fmt.Sprintf(`{"name":%q}`, name), http.StatusOK).decode(&project)
		return project, fmt.Sprintf("/d/compute/%d", project.ID)
	}
	project, path := newProject("replicated")
	var release model.ComputeDeployment
	admin.uploadWithSelection(path, "placement", `{"node_type":"compute_node","replicas":2}`, archive, http.StatusOK).decode(&release)
	admin.release(path, "prepare", release.ID, 0, http.StatusOK).decode(&project)
	var history []model.ComputeDeploymentView
	admin.send(http.MethodGet, path+"/deployments", "", nil, http.StatusOK).decode(&history)
	require.Len(t, history, 1)
	require.Equal(t, first.ID, history[0].ExecutorNodeID)
	require.Len(t, history[0].Replicas, 2)
	require.Equal(t, third.ID, history[0].Replicas[1].ExecutorNodeID)
	require.NotNil(t, history[0].Replicas[1].ReservedUntil)
	endpoint := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, release.ID)
	spare.send(http.MethodGet, endpoint+"/package?revision=1", "", nil, http.StatusNotFound)
	backup.send(http.MethodGet, endpoint+"/package?revision=1", "", nil, http.StatusOK)
	primary.post(endpoint+"/claim", `{"revision":1,"previous_attempt":0}`, http.StatusOK)
	primary.post(endpoint+"/claim", `{"revision":1,"previous_attempt":1}`, http.StatusOK)
	primary.post(endpoint+"/readiness", `{"revision":1,"attempt":2,"sequence":9,"ready":true}`, http.StatusOK)
	admin.release(path, "activate", release.ID, 1, http.StatusConflict)
	backup.post(endpoint+"/claim", `{"revision":1,"previous_attempt":0}`, http.StatusOK)
	backup.post(endpoint+"/readiness", `{"revision":1,"attempt":1,"sequence":1,"ready":true}`, http.StatusOK)
	admin.release(path, "activate", release.ID, 1, http.StatusOK).decode(&project)

	// A current replica must not be recreated while an expired one is replaced.
	require.NoError(t, conn.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", release.ID, third.ID).
		Updates(map[string]any{"ready_until": nil, "reserved_until": time.Now().UTC().Add(-time.Second)}).Error)
	admin.release(path, "prepare", release.ID, 2, http.StatusOK).decode(&project)
	require.EqualValues(t, 1, project.ReleaseSequence)
	require.Equal(t, release.ID, *project.ActiveDeploymentID)
	primary.send(http.MethodGet, endpoint+"/package?revision=1", "", nil, http.StatusOK)
	spare.send(http.MethodGet, endpoint+"/package?revision=3", "", nil, http.StatusOK)
	backup.send(http.MethodGet, endpoint+"/package?revision=1", "", nil, http.StatusNotFound)

	var next, competing model.ComputeDeployment
	selection := fmt.Sprintf(`{"node_type":"compute_node","executor_node_ids":[%d,%d],"min_ready":1}`, third.ID, first.ID)
	admin.uploadWithSelection(path, "placement", selection, archive, http.StatusOK).decode(&next)
	admin.release(path, "prepare", next.ID, 3, http.StatusOK).decode(&project)
	other, otherPath := newProject("competing")
	admin.uploadWithSelection(otherPath, "placement", selection, archive, http.StatusOK).decode(&competing)
	admin.release(otherPath, "prepare", competing.ID, 0, http.StatusConflict)
	unchanged, err := repository.GetComputeProject(t.Context(), other.ID)
	require.NoError(t, err)
	require.Zero(t, unchanged.IntentRevision)
	require.Nil(t, unchanged.PendingDeploymentID)
	history = nil
	admin.send(http.MethodGet, otherPath+"/deployments", "", nil, http.StatusOK).decode(&history)
	require.Empty(t, history[0].Replicas)

	require.NoError(t, conn.Model(&model.ComputePreparation{}).Where("deployment_id = ?", next.ID).
		Update("reserved_until", time.Now().UTC().Add(-time.Second)).Error)
	nextEndpoint := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, next.ID)
	primary.send(http.MethodGet, nextEndpoint+"/package?revision=4", "", nil, http.StatusNotFound)
	admin.release(path, "prepare", next.ID, 4, http.StatusOK).decode(&project)
	require.EqualValues(t, 5, project.IntentRevision)
	primary.post(nextEndpoint+"/claim", `{"revision":4,"previous_attempt":0}`, http.StatusNotFound)
	primary.post(nextEndpoint+"/claim", `{"revision":5,"previous_attempt":0}`, http.StatusOK)
	primary.post(nextEndpoint+"/readiness", `{"revision":5,"attempt":1,"sequence":1,"ready":true}`, http.StatusOK)
	admin.release(path, "activate", next.ID, 5, http.StatusOK).decode(&project)
	require.Equal(t, next.ID, *project.ActiveDeploymentID)
	require.EqualValues(t, 2, project.ReleaseSequence)
}

func testComputePlacement(t *testing.T, conn *gorm.DB, admin, node, outsider computeTestClient, executor, other model.OpenFlareNode, archive []byte) {
	t.Helper()
	admin.t, node.t, outsider.t = t, t, t
	newProject := func(name string) (model.ComputeProject, string) {
		var project model.ComputeProject
		admin.post("/d/compute", fmt.Sprintf(`{"name":%q}`, name), http.StatusOK).decode(&project)
		return project, fmt.Sprintf("/d/compute/%d", project.ID)
	}
	project, path := newProject("conditional")
	const policy = `{"node_type":"edge_node","min_effective_cpu_millis":800,"min_memory_available_bytes":268435456}`
	var deployment model.ComputeDeployment
	admin.uploadWithSelection(path, "placement", policy, archive, http.StatusOK).decode(&deployment)
	require.Zero(t, deployment.ExecutorNodeID)
	require.NotNil(t, deployment.Placement)
	admin.release(path, "prepare", deployment.ID, 0, http.StatusConflict)

	report := func(client computeTestClient, cpu int, direct bool) {
		body := fmt.Sprintf(`{"ip":"192.0.2.12","version":"test","engine":"pingora","contract_version":%d,"config_sync_version":%d,
			"compute_executor_supported":true,"compute_capacity":{"architecture":"aarch64","runtime":%q,"direct_ingress":%t,"affinity_cores":4,
			"effective_cpu_millis":%d,"memory_limit_bytes":536870912,"memory_available_bytes":402653184,
			"invocation_slots":1,"free_invocation_slots":1,"deployment_slots":2,"free_deployment_slots":2}}`,
			edgeconfig.ContractVersion, protocol.EdgeConfigSyncVersion, computepackage.RuntimeWASIHTTP, direct, cpu)
		client.post("/agent/nodes/heartbeat", body, http.StatusOK)
	}
	report(node, 1000, false)
	report(outsider, 500, false)
	admin.release(path, "prepare", deployment.ID, 0, http.StatusOK).decode(&project)
	node.expectAssignments(executor, deployment.ID)
	outsider.expectAssignments(other)
	var history []model.ComputeDeploymentView
	admin.send(http.MethodGet, path+"/deployments", "", nil, http.StatusOK).decode(&history)
	require.Len(t, history, 1)
	require.Equal(t, executor.ID, history[0].ExecutorNodeID)
	require.Equal(t, deployment.Placement, history[0].Placement)

	_, nextPath := newProject("second claim")
	var next model.ComputeDeployment
	admin.uploadWithSelection(nextPath, "placement", policy, archive, http.StatusOK).decode(&next)
	admin.release(nextPath, "prepare", next.ID, 0, http.StatusOK)
	_, thirdPath := newProject("full node")
	var third model.ComputeDeployment
	admin.uploadWithSelection(thirdPath, "placement", policy, archive, http.StatusOK).decode(&third)
	admin.release(thirdPath, "prepare", third.ID, 0, http.StatusConflict)
	admin.release(path, "revoke", 0, project.IntentRevision, http.StatusOK)
	admin.release(thirdPath, "prepare", third.ID, 0, http.StatusOK)
	node.expectAssignments(executor, next.ID, third.ID)
	admin.release(nextPath, "revoke", 0, 1, http.StatusOK)
	multi, multiPath := newProject("two-edge-executors")
	var replicated model.ComputeDeployment
	placement := fmt.Sprintf(`{"node_type":"edge_node","executor_node_ids":[%d,%d]}`, executor.ID, other.ID)
	admin.uploadWithSelection(multiPath, "placement", placement, archive, http.StatusOK).decode(&replicated)
	admin.release(multiPath, "prepare", replicated.ID, 0, http.StatusConflict)
	for _, endpoint := range []struct {
		node   model.OpenFlareNode
		client computeTestClient
	}{{executor, node}, {other, outsider}} {
		url := fmt.Sprintf("https://%s.example.test", endpoint.node.NodeID)
		require.NoError(t, conn.Model(&endpoint.node).Update("compute_direct_url", url).Error)
		report(endpoint.client, 1000, true)
	}
	admin.release(multiPath, "prepare", replicated.ID, multi.IntentRevision, http.StatusOK)
	var placed model.ComputeDeploymentView
	admin.send(http.MethodGet, fmt.Sprintf("%s/deployments/%d", multiPath, replicated.ID), "", nil, http.StatusOK).decode(&placed)
	require.Len(t, placed.Replicas, 2)
}

func computeTestNode(t *testing.T, name string) model.OpenFlareNode {
	t.Helper()
	token, err := model.GenerateTokenString()
	require.NoError(t, err)
	return model.OpenFlareNode{NodeID: name, Name: name, AccessToken: token, NodeType: "edge_node", Engine: "pingora",
		CapabilitiesJSON: fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability)}
}

type computeTestClient struct {
	t             *testing.T
	router        http.Handler
	header, token string
}

type computeTestResponse struct {
	t   *testing.T
	rec *httptest.ResponseRecorder
}

func (client computeTestClient) send(method, path, contentType string, body io.Reader, status int) computeTestResponse {
	client.t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set(client.header, client.token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	client.router.ServeHTTP(rec, req)
	require.Equal(client.t, status, rec.Code, "%s %s: %s", method, path, rec.Body)
	return computeTestResponse{t: client.t, rec: rec}
}

func (result computeTestResponse) decode(dest any) {
	result.t.Helper()
	var envelope struct{ Data json.RawMessage }
	require.NoError(result.t, json.Unmarshal(result.rec.Body.Bytes(), &envelope))
	require.NoError(result.t, json.Unmarshal(envelope.Data, dest))
}

func (client computeTestClient) post(path, body string, status int) computeTestResponse {
	client.t.Helper()
	return client.send(http.MethodPost, path, "application/json", bytes.NewBufferString(body), status)
}

func (client computeTestClient) release(basePath, operation string, id uint, revision uint64, status int) computeTestResponse {
	client.t.Helper()
	return client.post(basePath+"/"+operation, fmt.Sprintf(`{"deployment_id":%d,"intent_revision":%d}`, id, revision), status)
}

func (client computeTestClient) upload(basePath string, executorID uint, content []byte, status int) computeTestResponse {
	client.t.Helper()
	return client.uploadWithSelection(basePath, "executor_node_id", fmt.Sprint(executorID), content, status)
}

func (client computeTestClient) uploadWithSelection(basePath, field, selection string, content []byte, status int) computeTestResponse {
	client.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if field != "" {
		require.NoError(client.t, form.WriteField(field, selection))
	}
	file, err := form.CreateFormFile("file", "function.zip")
	require.NoError(client.t, err)
	_, err = file.Write(content)
	require.NoError(client.t, err)
	require.NoError(client.t, form.Close())
	return client.send(http.MethodPost, basePath+"/deployments", form.FormDataContentType(), &body, status)
}

func (client computeTestClient) expectAssignments(node model.OpenFlareNode, ids ...uint) {
	client.t.Helper()
	assignments, err := repository.ListComputeAssignments(client.t.Context(), &node)
	require.NoError(client.t, err)
	actual := make([]uint, 0, len(assignments))
	for _, assignment := range assignments {
		actual = append(actual, assignment.ID)
	}
	require.ElementsMatch(client.t, ids, actual)
	data, err := json.Marshal(assignments)
	require.NoError(client.t, err)
	digest := sha256.Sum256(data)
	path := fmt.Sprintf("/agent/config/pull?key=compute.v1&sha256=%x", digest)
	if node.NodeType == model.OpenFlareComputeNodeType {
		path = fmt.Sprintf("/agent/compute/assignments?sha256=%x", digest)
	}
	result := client.send(http.MethodGet, path, "", nil, http.StatusOK)
	require.Equal(client.t, data, result.rec.Body.Bytes())
}
