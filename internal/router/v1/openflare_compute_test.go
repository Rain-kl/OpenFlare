// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package v1

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	computeapp "github.com/Rain-kl/OpenFlare/internal/apps/openflare/compute"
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
	sqlDB, err := conn.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, conn.AutoMigrate(&model.SystemConfig{}, &model.TaskExecution{}, &model.Upload{}, &model.UploadStat{},
		&model.OpenFlareNode{}, &model.ProxyRoute{}, &model.ComputeTarget{}, &model.ComputeTargetNode{},
		&model.OpenFlareNodeTag{}, &model.OpenFlareNodeTagBinding{},
		&model.ComputeProject{}, &model.ComputeDeployment{}, &model.ComputePreparation{},
		&model.ComputeEdgeAttachment{}, &model.ComputePathObservation{}, &model.Tunnel{}))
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
	admin := computeTestClient{t: t, router: router, header: "X-Access-Token", token: token}

	var project model.ComputeProject
	admin.send(http.MethodPost, "/d/compute", "application/json", bytes.NewBufferString(`{"name":"function"}`), http.StatusOK).decode(&project)
	require.NotZero(t, project.ID)
	basePath := fmt.Sprintf("/d/compute/%d", project.ID)
	var loadedProject model.ComputeProject
	admin.send(http.MethodGet, basePath, "", nil, http.StatusOK).decode(&loadedProject)
	require.Equal(t, project.ID, loadedProject.ID)

	// Retired prepare/activate routes must no longer be mounted.
	admin.post(basePath+"/prepare", `{"deployment_id":1,"intent_revision":0}`, http.StatusNotFound)
	admin.post(basePath+"/activate", `{"deployment_id":1,"intent_revision":0}`, http.StatusNotFound)

	const component = "\x00asm\x0d\x00\x01\x00"
	var archive bytes.Buffer
	_, err = computepackage.Build(&archive, bytes.NewBufferString(component))
	require.NoError(t, err)
	admin.upload(basePath, []byte("invalid"), http.StatusBadRequest)
	var first, second model.ComputeDeployment
	admin.upload(basePath, []byte(component), http.StatusOK).decode(&first)
	admin.upload(basePath, archive.Bytes(), http.StatusOK).decode(&second)
	require.Equal(t, "upload", first.Source)
	require.Equal(t, second.PackageSHA256, first.PackageSHA256)

	var history []model.ComputeDeploymentView
	admin.send(http.MethodGet, basePath+"/deployments", "", nil, http.StatusOK).decode(&history)
	require.Len(t, history, 2)
	require.Equal(t, second.ID, history[0].ID)
	require.Equal(t, first.SourceRef, history[1].SourceRef)
	var loadedDeployment model.ComputeDeploymentView
	admin.send(http.MethodGet, fmt.Sprintf("%s/deployments/%d", basePath, first.ID), "", nil, http.StatusOK).decode(&loadedDeployment)
	require.Equal(t, first.PackageSHA256, loadedDeployment.PackageSHA256)

	var stored model.Upload
	require.NoError(t, conn.Where("type = ?", upload.ReservedComputeDeploymentType).First(&stored).Error)
	_, err = upload.Remove(t.Context(), stored.ID)
	require.ErrorIs(t, err, upload.ErrReservedUploadType)

	// Deploying without any reachable Edge ingress or online executors must still succeed.
	admin.post(basePath+"/deploy", fmt.Sprintf(`{"deployment_id":%d,"intent_revision":0}`, first.ID), http.StatusOK).decode(&project)
	require.EqualValues(t, 1, project.IntentRevision)
	require.Len(t, project.Targets, 1)
	require.EqualValues(t, 0, project.Targets[0].RegionID)
	require.Equal(t, first.ID, project.Targets[0].DeploymentID)

	// Embedded Edge executor and standalone Compute nodes reconcile targets and fence stale claims/sequences.
	embedded := computeTestNode(t, "embedded-edge", "edge_node", owner.ID)
	outsiderNode := computeTestNode(t, "outsider-compute", model.OpenFlareComputeNodeType, owner.ID+1)
	for _, n := range []*model.OpenFlareNode{&embedded, &outsiderNode} {
		require.NoError(t, conn.Create(n).Error)
		nodeID := n.NodeID
		t.Cleanup(func() { agent.InvalidateNodeAccessTokenCache(nodeID) })
	}
	embeddedClient := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: embedded.AccessToken}
	outsider := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: outsiderNode.AccessToken}

	embeddedClient.post("/agent/nodes/heartbeat", fmt.Sprintf(`{"ip":"192.0.2.10","version":"test","engine":"pingora","contract_version":%d,"config_sync_version":%d,"compute_executor_supported":true}`,
		edgeconfig.ContractVersion, protocol.EdgeConfigSyncVersion), http.StatusOK)
	embeddedClient.expectAssignments(embedded, first.ID)
	outsider.expectAssignments(outsiderNode)

	firstPath := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, first.ID)
	outsider.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusNotFound)
	embeddedClient.send(http.MethodGet, firstPath+"/package?revision=2", "", nil, http.StatusNotFound)
	pkgResp := embeddedClient.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusOK)
	require.Equal(t, archive.Bytes(), pkgResp.rec.Body.Bytes())
	require.Equal(t, "private, no-store", pkgResp.rec.Header().Get("Cache-Control"))

	require.NoError(t, conn.Model(&embedded).UpdateColumn("capabilities_json", "[]").Error)
	embeddedClient.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusForbidden)
	require.NoError(t, conn.Model(&embedded).UpdateColumn("capabilities_json", fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability)).Error)

	embeddedClient.post(firstPath+"/claim", `{"revision":1,"previous_attempt":0}`, http.StatusOK)
	embeddedClient.post(firstPath+"/claim", `{"revision":1,"previous_attempt":1}`, http.StatusOK)
	embeddedClient.post(firstPath+"/readiness", `{"revision":1,"attempt":1,"sequence":1,"ready":true}`, http.StatusConflict)
	embeddedClient.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":2,"ready":false}`, http.StatusOK)
	embeddedClient.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":1,"ready":true}`, http.StatusConflict)
	embeddedClient.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":3,"ready":true}`, http.StatusOK)
	testComputeRuntimeLogStream(t, admin, embeddedClient, outsider, basePath, first.ID, embedded.NodeID)

	// Revoke removes all targets and replicas and increments intent revision.
	var revoked model.ComputeProject
	admin.post(basePath+"/revoke", fmt.Sprintf(`{"intent_revision":%d}`, project.IntentRevision), http.StatusOK).decode(&revoked)
	project = revoked
	require.Empty(t, project.Targets)
	admin.send(http.MethodGet, basePath, "", nil, http.StatusOK).decode(&loadedProject)
	require.Empty(t, loadedProject.Targets)
	embeddedClient.expectAssignments(embedded)
	embeddedClient.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusNotFound)

	t.Run("regional rollout and convergence", func(t *testing.T) {
		testRegionalComputeDeploy(t, conn, admin, owner.ID, archive.Bytes())
	})
}

func testComputeRuntimeLogStream(t *testing.T, admin, executor, outsider computeTestClient, basePath string, deploymentID uint, nodeID string) {
	t.Helper()
	server := httptest.NewServer(admin.router)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+basePath+"/runtime-logs", nil)
	require.NoError(t, err)
	request.Header.Set(admin.header, admin.token)
	stream, err := server.Client().Do(request)
	require.NoError(t, err)
	defer func() { require.NoError(t, stream.Body.Close()) }()
	require.Equal(t, http.StatusOK, stream.StatusCode)
	require.Contains(t, stream.Header.Get("Content-Type"), "text/event-stream")
	scanner := bufio.NewScanner(stream.Body)
	readEvent := func(event string) string {
		t.Helper()
		for scanner.Scan() {
			if scanner.Text() == "event:"+event {
				require.True(t, scanner.Scan())
				return scanner.Text()
			}
		}
		t.Fatalf("missing SSE event %s: %v", event, scanner.Err())
		return ""
	}
	readEvent("ready")
	const endpoint = "/agent/compute/runtime-logs"
	executor.post(endpoint, fmt.Sprintf(`[{"deployment_id":%d,"time_ms":1796270000000,"stream":"invalid","message":"invalid"}]`, deploymentID), http.StatusBadRequest)
	outsider.post(endpoint, fmt.Sprintf(`[{"deployment_id":%d,"time_ms":1796270000000,"stream":"stderr","message":"wrong node"}]`, deploymentID), http.StatusOK)
	executor.post(endpoint, fmt.Sprintf(`[{"deployment_id":%d,"time_ms":1796270000000,"stream":"stdout","message":"guest output"}]`, deploymentID), http.StatusOK)
	require.Contains(t, readEvent("logs"), fmt.Sprintf(`"message":"guest output","node_id":%q`, nodeID))
}

func testRegionalComputeDeploy(t *testing.T, conn *gorm.DB, admin computeTestClient, ownerID uint64, archive []byte) {
	t.Helper()
	admin.t = t
	region := model.OpenFlareNodeTag{OwnerUserID: ownerID, Kind: model.NodeTagRegion, Name: "West", Slug: "west"}
	require.NoError(t, conn.Create(&region).Error)

	makeExecutor := func(name string, tagged bool) (model.OpenFlareNode, computeTestClient) {
		node := computeTestNode(t, name, model.OpenFlareComputeNodeType, ownerID)
		node.CapabilitiesJSON = fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability)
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
	edgeNode := computeTestNode(t, "regional-edge", "edge_node", ownerID)
	edgeNode.HostFingerprint = "regional-host"
	require.NoError(t, conn.Create(&edgeNode).Error)
	t.Cleanup(func() { agent.InvalidateNodeAccessTokenCache(edgeNode.NodeID) })

	var project model.ComputeProject
	admin.post("/d/compute", `{"name":"regional"}`, http.StatusOK).decode(&project)
	path := fmt.Sprintf("/d/compute/%d", project.ID)
	var old, next, third model.ComputeDeployment
	admin.upload(path, archive, http.StatusOK).decode(&old)
	admin.upload(path, archive, http.StatusOK).decode(&next)
	admin.upload(path, archive, http.StatusOK).decode(&third)

	deploy := func(id, scope uint, revision uint64, status int) model.ComputeProject {
		var out model.ComputeProject
		res := admin.post(path+"/deploy", fmt.Sprintf(`{"deployment_id":%d,"intent_revision":%d,"region_id":%d}`, id, revision, scope), status)
		if status == http.StatusOK {
			res.decode(&out)
		}
		return out
	}
	checkin := func(client computeTestClient) {
		client.post("/agent/compute/heartbeat", fmt.Sprintf(`{"version":"test","config_sync_version":%d,"host_fingerprint":"regional-host","invoke_socket_path":"/run/openflare-compute/function.sock"}`,
			protocol.EdgeConfigSyncVersion), http.StatusOK)
	}
	start := func(client computeTestClient, id uint, revision uint64, ready bool) {
		endpoint := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, id)
		client.post(endpoint+"/claim", fmt.Sprintf(`{"revision":%d,"previous_attempt":0}`, revision), http.StatusOK)
		client.post(endpoint+"/readiness", fmt.Sprintf(`{"revision":%d,"attempt":1,"sequence":1,"ready":%t}`, revision, ready), http.StatusOK)
	}

	// Idempotent retry and stale revision check, plus concurrent deploy safety.
	project = deploy(old.ID, region.ID, 0, http.StatusOK)
	deploy(old.ID, region.ID, 0, http.StatusOK)
	deploy(next.ID, region.ID, 0, http.StatusConflict)

	var projects []model.ComputeProject
	admin.send(http.MethodGet, "/d/compute", "", nil, http.StatusOK).decode(&projects)
	require.Equal(t, project.ID, projects[0].ID)
	require.Len(t, projects[0].Targets, 1)
	require.Equal(t, old.ID, projects[0].Targets[0].DeploymentID)
	require.ErrorIs(t, repository.DeleteOpenFlareNodeTag(t.Context(), ownerID, region.ID), repository.ErrNodeRegionInUse)

	// Bind both sub-region and main-region sites.
	require.NoError(t, conn.Create(&model.ProxyRoute{SiteName: "regional.example", UpstreamType: "compute", Enabled: true,
		ComputeProjectID: &project.ID, ComputeRegionID: region.ID}).Error)
	require.NoError(t, conn.Create(&model.ProxyRoute{SiteName: "main.example", UpstreamType: "compute", Enabled: true,
		ComputeProjectID: &project.ID, ComputeRegionID: 0}).Error)

	// Initial rollout in sub-region does not affect main region.
	checkin(first)
	checkin(second)
	checkin(mainClient)
	mainClient.expectAssignments(main)
	start(first, old.ID, 1, true)
	start(second, old.ID, 1, true)

	// Deploy next (#2) to sub-region; first succeeds while second fails and keeps serving old (#1).
	project = deploy(next.ID, region.ID, project.IntentRevision, http.StatusOK)
	checkin(first)
	checkin(second)
	start(first, next.ID, project.IntentRevision, true)
	start(second, next.ID, project.IntentRevision, false)

	_, serving, err := repository.ListComputeRouting(t.Context(), ownerID, time.Now().UTC(), true)
	require.NoError(t, err)
	require.Len(t, serving, 2)
	require.Equal(t, a.ID, serving[0].NodeID)
	require.Equal(t, next.ID, serving[0].DeploymentID)
	require.Equal(t, b.ID, serving[1].NodeID)
	require.Equal(t, old.ID, serving[1].DeploymentID)

	// Replica a keeps old (#1) during drain window, then releases it once retire_at passes.
	first.expectAssignments(a, old.ID, next.ID)
	require.NoError(t, conn.Model(&model.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", old.ID, a.ID).
		UpdateColumn("retire_at", time.Now().UTC().Add(-time.Second)).Error)
	first.expectAssignments(a, next.ID)
	second.expectAssignments(b, old.ID, next.ID)

	// Deploy third (#3) concurrently with stale next/old race: only one succeeds and cannot back-flow.
	staleRev := project.IntentRevision
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for idx, depID := range []uint{third.ID, old.ID} {
		wg.Add(1)
		go func(i int, d uint) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, path+"/deploy",
				bytes.NewBufferString(fmt.Sprintf(`{"deployment_id":%d,"intent_revision":%d,"region_id":%d}`, d, staleRev, region.ID)))
			req.Header.Set(admin.header, admin.token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			admin.router.ServeHTTP(rec, req)
			codes[i] = rec.Code
		}(idx, depID)
	}
	wg.Wait()
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, codes)

	// Deploy old (#1) cleanly back to sub-region, then deploy next (#2) to main region without clearing sub-region.
	admin.send(http.MethodGet, path, "", nil, http.StatusOK).decode(&project)
	project = deploy(old.ID, region.ID, project.IntentRevision, http.StatusOK)
	checkin(second)
	second.expectAssignments(b, old.ID)
	_, serving, err = repository.ListComputeRouting(t.Context(), ownerID, time.Now().UTC(), true)
	require.NoError(t, err)
	require.Len(t, serving, 2)
	require.Equal(t, old.ID, serving[1].DeploymentID)

	project = deploy(next.ID, 0, project.IntentRevision, http.StatusOK)
	require.Len(t, project.Targets, 2)
	checkin(mainClient)
	mainClient.expectAssignments(main, next.ID)
	start(mainClient, next.ID, project.IntentRevision, true)

	// Legacy non-rolling Edge wire compat derives main-region active target & matching replicas.
	legacyReleases, legacyRoutes, _, err := computeapp.BuildComputeRouting(t.Context(), &edgeNode)
	require.NoError(t, err)
	require.Len(t, legacyReleases, 1)
	require.Equal(t, next.ID, legacyReleases[0].DeploymentID)
	require.Equal(t, project.IntentRevision, legacyReleases[0].ReleaseSequence)
	require.False(t, legacyReleases[0].Rolling)
	require.Len(t, legacyRoutes, 1)
	require.Len(t, legacyRoutes[0].Replicas, 1)
	require.Equal(t, main.ID, legacyRoutes[0].Replicas[0].NodeID)

	// Moving node a from sub-region to main region converges its running assignments.
	require.NoError(t, conn.Where("node_id = ?", a.NodeID).Delete(&model.OpenFlareNodeTagBinding{}).Error)
	checkin(first)
	first.expectAssignments(a, next.ID)

	selectMainNodes := func(ids []uint, revision uint64, status int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"deployment_id": next.ID, "intent_revision": revision, "executor_node_ids": ids,
		})
		require.NoError(t, err)
		response := admin.post(path+"/deploy", string(body), status)
		if status == http.StatusOK {
			project = model.ComputeProject{}
			response.decode(&project)
		}
	}
	selectMainNodes([]uint{b.ID}, project.IntentRevision, http.StatusBadRequest)
	previousRevision := project.IntentRevision
	selectMainNodes([]uint{a.ID, a.ID}, previousRevision, http.StatusOK)
	require.Equal(t, previousRevision+1, project.IntentRevision)
	require.Equal(t, []model.ComputeTargetNode{{NodeID: a.ID}}, project.Targets[0].ExecutorNodes)
	selectMainNodes([]uint{a.ID}, previousRevision, http.StatusOK)
	require.Equal(t, previousRevision+1, project.IntentRevision)
	require.Equal(t, []model.ComputeTargetNode{{NodeID: a.ID}},
		deploy(next.ID, 0, project.IntentRevision, http.StatusOK).Targets[0].ExecutorNodes)
	selectMainNodes([]uint{main.ID}, previousRevision, http.StatusConflict)
	checkin(mainClient)
	var retired model.ComputePreparation
	require.NoError(t, conn.Where("deployment_id = ? AND executor_node_id = ?", next.ID, main.ID).First(&retired).Error)
	require.False(t, retired.Serving)
	require.NotNil(t, retired.RetireAt)
	checkin(first)
	start(first, next.ID, project.IntentRevision, true)
	_, serving, err = repository.ListComputeRouting(t.Context(), ownerID, time.Now().UTC(), true)
	require.NoError(t, err)
	var mainServing []uint
	for _, replica := range serving {
		if replica.RegionID == 0 {
			mainServing = append(mainServing, replica.NodeID)
		}
	}
	require.Equal(t, []uint{a.ID}, mainServing)
	runtime := func(action string, revision uint64, status int) {
		t.Helper()
		resp := admin.post(path+"/runtime", fmt.Sprintf(`{"action":%q,"intent_revision":%d}`, action, revision), status)
		if status == http.StatusOK {
			resp.decode(&project)
		}
	}
	previousRevision = project.IntentRevision
	runtime("stop", previousRevision, http.StatusOK)
	require.True(t, project.Stopped)
	require.Equal(t, []model.ComputeTargetNode{{NodeID: a.ID}}, project.Targets[0].ExecutorNodes)
	checkin(first)
	first.expectAssignments(a)
	releases, serving, err := repository.ListComputeRouting(t.Context(), ownerID, time.Now().UTC(), true)
	require.NoError(t, err)
	require.Empty(t, releases)
	require.Empty(t, serving)
	runtime("start", previousRevision, http.StatusConflict)
	runtime("restart", project.IntentRevision, http.StatusConflict)
	runtime("start", project.IntentRevision, http.StatusOK)
	require.False(t, project.Stopped)
	checkin(first)
	checkin(mainClient)
	first.expectAssignments(a, next.ID)
	mainClient.expectAssignments(main)
	start(first, next.ID, project.IntentRevision, true)
	previousRevision = project.IntentRevision
	runtime("restart", previousRevision, http.StatusOK)
	require.Equal(t, previousRevision+1, project.IntentRevision)
	oldReadinessPath := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d/readiness", project.ID, next.ID)
	first.post(oldReadinessPath, fmt.Sprintf(`{"revision":%d,"attempt":1,"sequence":2,"ready":true}`, previousRevision), http.StatusNotFound)
	checkin(first)
	assignments, err := repository.ListComputeAssignments(t.Context(), &a)
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	require.Equal(t, project.IntentRevision, assignments[0].RuntimeGeneration)
	start(first, next.ID, project.IntentRevision, true)

	selectMainNodes([]uint{}, project.IntentRevision, http.StatusOK)
	require.Empty(t, project.Targets[0].ExecutorNodes)
	checkin(mainClient)
	start(mainClient, next.ID, project.IntentRevision, true)

	// Revoke clears all targets and replicas and lets obsolete packages reclaim after grace window.
	var revoked model.ComputeProject
	admin.post(path+"/revoke", fmt.Sprintf(`{"intent_revision":%d}`, project.IntentRevision), http.StatusOK).decode(&revoked)
	project = revoked
	require.Empty(t, project.Targets)
	first.expectAssignments(a)
	second.expectAssignments(b)
	mainClient.expectAssignments(main)

	now := time.Now().UTC()
	past := now.Add(-2 * time.Minute)
	require.NoError(t, conn.Model(&model.ComputeDeployment{}).Where("project_id = ? AND last_targeted_at IS NOT NULL", project.ID).
		UpdateColumn("last_targeted_at", past).Error)
	obsolete, err := repository.ListObsoleteComputePackages(t.Context(), now, now.Add(-time.Minute), 0, 50)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(obsolete), 2)

	admin.send(http.MethodPatch, path, "application/json", bytes.NewBufferString(`{"name":"  Regional % demo  "}`), http.StatusOK).decode(&project)
	require.Equal(t, "Regional % demo", project.Name)
	admin.send(http.MethodGet, "/d/compute?search=regional%20%25&status=unpublished&sort=name&limit=1", "", nil, http.StatusOK).decode(&projects)
	require.Len(t, projects, 1)
	require.Equal(t, project.ID, projects[0].ID)
	admin.send(http.MethodGet, "/d/compute?search=regional%20%25&status=configured", "", nil, http.StatusOK).decode(&projects)
	require.Empty(t, projects)
	admin.send(http.MethodGet, "/d/compute?search=regional%20%25&sort=updated&offset=1", "", nil, http.StatusOK).decode(&projects)
	require.Empty(t, projects)
	admin.send(http.MethodDelete, path, "", nil, http.StatusConflict)
	require.NoError(t, conn.First(&next, next.ID).Error)
	require.NoError(t, conn.Where("compute_project_id = ?", project.ID).Delete(&model.ProxyRoute{}).Error)
	admin.send(http.MethodDelete, path, "", nil, http.StatusOK)
	admin.send(http.MethodGet, path, "", nil, http.StatusNotFound)
	var stored model.Upload
	require.NoError(t, conn.First(&stored, next.UploadID).Error)
	require.Equal(t, model.UploadStatusDeleted, stored.Status)
}

func computeTestNode(t *testing.T, name, nodeType string, ownerID uint64) model.OpenFlareNode {
	t.Helper()
	token, err := model.GenerateTokenString()
	require.NoError(t, err)
	return model.OpenFlareNode{
		OwnerUserID: ownerID, NodeID: name, Name: name, AccessToken: token, NodeType: nodeType, Engine: "pingora",
		CapabilitiesJSON: fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability),
	}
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

func (client computeTestClient) upload(basePath string, content []byte, status int) computeTestResponse {
	client.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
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
