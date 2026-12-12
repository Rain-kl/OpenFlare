// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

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

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func setupComputeAPIRouter(t *testing.T, conn *gorm.DB) *gin.Engine {
	t.Helper()
	sessionCookieName := "test_compute_session"
	if config.Config.App.SessionCookieName != "" {
		sessionCookieName = config.Config.App.SessionCookieName
	}
	cookieStore := cookie.NewStore([]byte("test_compute_session_secret"))
	cookieStore.Options(oauth.GetSessionOptions(3600))
	router := testhelper.NewTestGinEngine(sessions.Sessions(sessionCookieName, cookieStore))

	storage := objectstore.DefaultConfig()
	storage.Local.Root = t.TempDir()
	configJSON, err := json.Marshal(storage)
	require.NoError(t, err)
	require.NoError(t, conn.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&model.SystemConfig{Key: model.ConfigKeyStorageConfig, Value: string(configJSON), Type: "system"}).Error)

	objectstore.ResetCache()
	t.Cleanup(objectstore.ResetCache)
	t.Cleanup(settings.ResetSystemConfigRAMCacheForTest)

	registerOpenFlareComputeRoutes(router.Group("/d"))
	registerOpenFlareAgentRoutes(router.Group(""))
	return router
}

func executorCtxFromNode(n fixtures.OpenFlareNode) cpcompute.ExecutorContext {
	return cpcompute.ExecutorContext{
		ID:                    n.ID,
		NodeID:                n.NodeID,
		OwnerUserID:           n.OwnerUserID,
		NodeType:              n.NodeType,
		Engine:                n.Engine,
		AccessToken:           n.AccessToken,
		HasComputeExecutor:    n.HasCapability(protocol.ComputeExecutorCapability),
		HasComputeEdgeIngress: n.HasCapability(protocol.ComputeEdgeIngressCapability),
	}
}

func edgeRoutingCtxFromNode(n fixtures.OpenFlareNode) cpnode.EdgeRoutingContext {
	return cpnode.EdgeRoutingContext{
		ID:                    n.ID,
		NodeID:                n.NodeID,
		OwnerUserID:           n.OwnerUserID,
		HostFingerprint:       n.HostFingerprint,
		OFCPeerPort:           n.OFCPeerPort,
		HasComputeEdgeIngress: n.HasCapability(protocol.ComputeEdgeIngressCapability),
		HasEdgeMeshCompute:    n.HasCapability(protocol.EdgeMeshComputeCapability),
	}
}

func TestComputeReleaseAPI(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		router := setupComputeAPIRouter(t, conn)

		owner := seedUser(t, conn, "compute-admin", true)
		token := seedAccessToken(t, conn, owner, true)
		admin := computeTestClient{t: t, router: router, header: "X-Access-Token", token: token}

		outsiderUser := seedUser(t, conn, "compute-outsider-admin", true)
		outsiderToken := seedAccessToken(t, conn, outsiderUser, true)
		outsiderAdmin := computeTestClient{t: t, router: router, header: "X-Access-Token", token: outsiderToken}

		var project cpcompute.Project
		admin.send(http.MethodPost, "/d/compute", "application/json", bytes.NewBufferString(`{"name":"function"}`), http.StatusOK).decode(&project)
		require.NotZero(t, project.ID)
		basePath := fmt.Sprintf("/d/compute/%d", project.ID)
		var loadedProject cpcompute.Project
		admin.send(http.MethodGet, basePath, "", nil, http.StatusOK).decode(&loadedProject)
		require.Equal(t, project.ID, loadedProject.ID)

		// Cross-owner isolation: another admin cannot mutate or delete this project.
		outsiderAdmin.send(http.MethodPatch, basePath, "application/json", bytes.NewBufferString(`{"name":"hijack"}`), http.StatusNotFound)
		outsiderAdmin.post(basePath+"/deploy", `{"deployment_id":1,"intent_revision":0}`, http.StatusNotFound)
		outsiderAdmin.send(http.MethodDelete, basePath, "", nil, http.StatusNotFound)

		// Retired prepare/activate routes must no longer be mounted.
		admin.post(basePath+"/prepare", `{"deployment_id":1,"intent_revision":0}`, http.StatusNotFound)
		admin.post(basePath+"/activate", `{"deployment_id":1,"intent_revision":0}`, http.StatusNotFound)

		const component = "\x00asm\x0d\x00\x01\x00"
		var archive bytes.Buffer
		_, err := computepackage.Build(&archive, bytes.NewBufferString(component))
		require.NoError(t, err)
		admin.upload(basePath, []byte("invalid"), http.StatusBadRequest)
		var first, second cpcompute.Deployment
		admin.upload(basePath, []byte(component), http.StatusOK).decode(&first)
		admin.upload(basePath, archive.Bytes(), http.StatusOK).decode(&second)
		require.Equal(t, "upload", first.Source)
		require.Equal(t, second.PackageSHA256, first.PackageSHA256)

		var history []cpcompute.DeploymentView
		admin.send(http.MethodGet, basePath+"/deployments", "", nil, http.StatusOK).decode(&history)
		require.Len(t, history, 2)
		require.Equal(t, second.ID, history[0].ID)
		require.Equal(t, first.SourceRef, history[1].SourceRef)
		var loadedDeployment cpcompute.DeploymentView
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
		outsiderNode := computeTestNode(t, "outsider-compute", cpnode.OpenFlareComputeNodeType, owner.ID+1)
		for _, n := range []*fixtures.OpenFlareNode{&embedded, &outsiderNode} {
			require.NoError(t, conn.Create(n).Error)
			nodeID := n.NodeID
			t.Cleanup(func() { agent.InvalidateNodeAccessTokenCache(nodeID) })
		}
		embeddedClient := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: embedded.AccessToken}
		outsider := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: outsiderNode.AccessToken}

		embeddedClient.post("/agent/nodes/heartbeat", fmt.Sprintf(`{"schema_version":%d,"access_log_batches":[],"ip":"192.0.2.10","version":"test","engine":"pingora","contract_version":%d,"config_sync_version":%d,"compute_executor_supported":true}`,
			protocol.EdgeSchemaVersion, edgeconfig.ContractVersion, protocol.EdgeConfigSyncVersion), http.StatusOK)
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
		var revoked cpcompute.Project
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

type observedRouteReplica struct {
	NodeID       uint
	RegionID     uint
	DeploymentID uint
}

func flattenRollingReplicas(t *testing.T, edgeNode fixtures.OpenFlareNode) ([]cpcompute.Release, []observedRouteReplica) {
	t.Helper()
	releases, routes, _, err := publication.BuildRollingComputeRouting(t.Context(), edgeRoutingCtxFromNode(edgeNode))
	require.NoError(t, err)
	var out []observedRouteReplica
	for _, route := range routes {
		for _, rep := range route.Replicas {
			out = append(out, observedRouteReplica{
				NodeID:       rep.NodeID,
				RegionID:     route.RegionID,
				DeploymentID: rep.DeploymentID,
			})
		}
	}
	return releases, out
}

func testRegionalComputeDeploy(t *testing.T, conn *gorm.DB, admin computeTestClient, ownerID uint64, archive []byte) {
	t.Helper()
	admin.t = t
	region := fixtures.OpenFlareNodeTag{OwnerUserID: ownerID, Kind: cpnode.NodeTagRegion, Name: "West", Slug: "west"}
	require.NoError(t, conn.Create(&region).Error)

	makeExecutor := func(name string, tagged bool) (fixtures.OpenFlareNode, computeTestClient) {
		node := computeTestNode(t, name, cpnode.OpenFlareComputeNodeType, ownerID)
		node.HostFingerprint = "regional-host"
		node.ComputeInvokeSocket = "/run/openflare-compute/function.sock"
		node.CapabilitiesJSON = fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability)
		require.NoError(t, conn.Create(&node).Error)
		if tagged {
			require.NoError(t, conn.Create(&fixtures.OpenFlareNodeTagBinding{NodeID: node.NodeID, TagID: region.ID}).Error)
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

	var project cpcompute.Project
	admin.post("/d/compute", `{"name":"regional"}`, http.StatusOK).decode(&project)
	path := fmt.Sprintf("/d/compute/%d", project.ID)
	var old, next, third cpcompute.Deployment
	admin.upload(path, archive, http.StatusOK).decode(&old)
	admin.upload(path, archive, http.StatusOK).decode(&next)
	admin.upload(path, archive, http.StatusOK).decode(&third)

	deploy := func(id, scope uint, revision uint64, status int) cpcompute.Project {
		var out cpcompute.Project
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

	var projects []cpcompute.Project
	admin.send(http.MethodGet, "/d/compute", "", nil, http.StatusOK).decode(&projects)
	require.Equal(t, project.ID, projects[0].ID)
	require.Len(t, projects[0].Targets, 1)
	require.Equal(t, old.ID, projects[0].Targets[0].DeploymentID)
	require.ErrorIs(t, cpnode.DeleteTag(t.Context(), ownerID, region.ID), cpnode.ErrNodeRegionInUse)

	// Bind both sub-region and main-region sites.
	regionalRoute := fixtures.ProxyRoute{SiteName: "regional.example", UpstreamType: "compute", Enabled: true,
		ComputeProjectID: &project.ID, ComputeRegionID: region.ID}
	mainRoute := fixtures.ProxyRoute{SiteName: "main.example", UpstreamType: "compute", Enabled: true,
		ComputeProjectID: &project.ID, ComputeRegionID: 0}
	require.NoError(t, conn.Create(&regionalRoute).Error)
	require.NoError(t, conn.Create(&mainRoute).Error)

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

	_, serving := flattenRollingReplicas(t, edgeNode)
	require.Len(t, serving, 2)
	require.Equal(t, a.ID, serving[0].NodeID)
	require.Equal(t, next.ID, serving[0].DeploymentID)
	require.Equal(t, b.ID, serving[1].NodeID)
	require.Equal(t, old.ID, serving[1].DeploymentID)

	// Replica a keeps old (#1) during drain window, then releases it once retire_at passes.
	first.expectAssignments(a, old.ID, next.ID)
	require.NoError(t, conn.Model(&fixtures.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", old.ID, a.ID).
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

	// Deploy old (#1) cleanly back to sub-region (note node b was offline during #3, reconnects on checkin), then deploy next (#2) to main region.
	admin.send(http.MethodGet, path, "", nil, http.StatusOK).decode(&project)
	project = deploy(old.ID, region.ID, project.IntentRevision, http.StatusOK)
	checkin(second)
	second.expectAssignments(b, old.ID)
	_, serving = flattenRollingReplicas(t, edgeNode)
	require.Len(t, serving, 2)
	require.Equal(t, old.ID, serving[1].DeploymentID)

	project = deploy(next.ID, 0, project.IntentRevision, http.StatusOK)
	require.Len(t, project.Targets, 2)
	checkin(mainClient)
	mainClient.expectAssignments(main, next.ID)
	start(mainClient, next.ID, project.IntentRevision, true)

	active, serving := flattenRollingReplicas(t, edgeNode)
	require.Contains(t, active, cpcompute.Release{ProjectID: project.ID, DeploymentID: next.ID, ReleaseSequence: project.IntentRevision, Rolling: true})
	require.Contains(t, serving, observedRouteReplica{NodeID: main.ID, DeploymentID: next.ID})

	// With the main binding disabled, a heartbeat still publishes both targets
	// but only the West replicas, each pinned to its own ready package.
	require.NoError(t, conn.Model(&mainRoute).Update("enabled", false).Error)
	edgeClient := computeTestClient{t: t, router: admin.router, header: "X-Agent-Token", token: edgeNode.AccessToken}
	var heartbeat agent.HeartbeatResponse
	edgeClient.post("/agent/nodes/heartbeat", fmt.Sprintf(`{"schema_version":%d,"access_log_batches":[],"ip":"192.0.2.12","version":"test","engine":"pingora","contract_version":%d,"config_sync_version":%d,"compute_routing_supported":true,"host_fingerprint":%q}`,
		protocol.EdgeSchemaVersion, edgeconfig.ContractVersion, protocol.EdgeConfigSyncVersion, edgeNode.HostFingerprint), http.StatusOK).decode(&heartbeat)
	require.NotNil(t, heartbeat.ComputeReleases)
	require.Equal(t, active, *heartbeat.ComputeReleases)
	require.NotNil(t, heartbeat.ComputeRoutes)
	require.Len(t, *heartbeat.ComputeRoutes, 1)
	west := (*heartbeat.ComputeRoutes)[0]
	require.Equal(t, region.ID, west.RegionID)
	require.Equal(t, old.ID, west.DeploymentID)
	require.Len(t, west.Replicas, 2)
	require.Equal(t, a.ID, west.Replicas[0].NodeID)
	require.Equal(t, next.ID, west.Replicas[0].DeploymentID)
	require.Equal(t, b.ID, west.Replicas[1].NodeID)
	require.Equal(t, old.ID, west.Replicas[1].DeploymentID)
	require.NoError(t, conn.Model(&mainRoute).Update("enabled", true).Error)

	// Moving node a from sub-region to main region converges its running assignments.
	require.NoError(t, conn.Where("node_id = ?", a.NodeID).Delete(&fixtures.OpenFlareNodeTagBinding{}).Error)
	checkin(first)
	first.expectAssignments(a, next.ID)

	selectMainNodes := func(ids []uint, revision uint64, status int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"deployment_id": next.ID, "intent_revision": revision, "executor_node_ids": ids,
		})
		require.NoError(t, err)
		res := admin.post(path+"/deploy", string(body), status)
		if status == http.StatusOK {
			project = cpcompute.Project{}
			res.decode(&project)
		}
	}
	selectMainNodes([]uint{b.ID}, project.IntentRevision, http.StatusBadRequest)
	previousRevision := project.IntentRevision
	selectMainNodes([]uint{a.ID, a.ID}, previousRevision, http.StatusOK)
	require.Equal(t, previousRevision+1, project.IntentRevision)
	require.Equal(t, []cpcompute.TargetNode{{NodeID: a.ID}}, project.Targets[0].ExecutorNodes)
	selectMainNodes([]uint{a.ID}, previousRevision, http.StatusOK)
	require.Equal(t, previousRevision+1, project.IntentRevision)
	require.Equal(t, []cpcompute.TargetNode{{NodeID: a.ID}},
		deploy(next.ID, 0, project.IntentRevision, http.StatusOK).Targets[0].ExecutorNodes)
	selectMainNodes([]uint{main.ID}, previousRevision, http.StatusConflict)
	checkin(mainClient)
	var retired fixtures.ComputePreparation
	require.NoError(t, conn.Where("deployment_id = ? AND executor_node_id = ?", next.ID, main.ID).First(&retired).Error)
	require.False(t, retired.Serving)
	require.NotNil(t, retired.RetireAt)
	checkin(first)
	start(first, next.ID, project.IntentRevision, true)
	_, serving = flattenRollingReplicas(t, edgeNode)
	var mainServing []uint
	for _, replica := range serving {
		if replica.RegionID == 0 {
			mainServing = append(mainServing, replica.NodeID)
		}
	}
	require.Equal(t, []uint{a.ID}, mainServing)

	// Quarantining executor node a hides its routes and blocks heartbeat/agent compute endpoints.
	quarantinedAt := time.Now().UTC()
	require.NoError(t, conn.Model(&a).Update("quarantined_at", &quarantinedAt).Error)
	_, afterQuarantine := flattenRollingReplicas(t, edgeNode)
	for _, rep := range afterQuarantine {
		require.NotEqual(t, a.ID, rep.NodeID)
	}
	first.post("/agent/compute/heartbeat", fmt.Sprintf(`{"version":"test","config_sync_version":%d}`, protocol.EdgeConfigSyncVersion), http.StatusForbidden)
	require.NoError(t, conn.Model(&a).Update("quarantined_at", nil).Error)
	checkin(first)

	// Readiness expiry hides route while preserving published target release.
	expiredAt := time.Now().UTC().Add(-time.Second)
	require.NoError(t, conn.Model(&fixtures.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", next.ID, a.ID).
		Update("ready_until", &expiredAt).Error)
	relAfterExpire, servingAfterExpire := flattenRollingReplicas(t, edgeNode)
	require.NotEmpty(t, relAfterExpire)
	for _, rep := range servingAfterExpire {
		require.NotEqual(t, a.ID, rep.NodeID)
	}
	futureReady := time.Now().UTC().Add(30 * time.Second)
	require.NoError(t, conn.Model(&fixtures.ComputePreparation{}).Where("deployment_id = ? AND executor_node_id = ?", next.ID, a.ID).
		Update("ready_until", &futureReady).Error)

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
	require.Equal(t, []cpcompute.TargetNode{{NodeID: a.ID}}, project.Targets[0].ExecutorNodes)
	checkin(first)
	first.expectAssignments(a)
	releases, serving := flattenRollingReplicas(t, edgeNode)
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
	assignments, err := cpcompute.ListAssignments(t.Context(), executorCtxFromNode(a))
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	require.Equal(t, project.IntentRevision, assignments[0].RuntimeGeneration)
	start(first, next.ID, project.IntentRevision, true)

	selectMainNodes([]uint{}, project.IntentRevision, http.StatusOK)
	require.Empty(t, project.Targets[0].ExecutorNodes)
	checkin(mainClient)
	start(mainClient, next.ID, project.IntentRevision, true)

	// Revoke clears all targets and replicas and lets obsolete packages reclaim after grace window.
	var revoked cpcompute.Project
	admin.post(path+"/revoke", fmt.Sprintf(`{"intent_revision":%d}`, project.IntentRevision), http.StatusOK).decode(&revoked)
	project = revoked
	require.Empty(t, project.Targets)
	first.expectAssignments(a)
	second.expectAssignments(b)
	mainClient.expectAssignments(main)

	now := time.Now().UTC()
	past := now.Add(-2 * time.Minute)
	require.NoError(t, conn.Model(&fixtures.ComputeDeployment{}).Where("project_id = ? AND last_targeted_at IS NOT NULL", project.ID).
		UpdateColumn("last_targeted_at", past).Error)
	obsolete, err := cpcompute.ListObsoletePackages(t.Context(), now, now.Add(-time.Minute), 0, 50)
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
	var storedDep fixtures.ComputeDeployment
	require.NoError(t, conn.First(&storedDep, next.ID).Error)
	require.NoError(t, conn.Where("compute_project_id = ?", project.ID).Delete(&fixtures.ProxyRoute{}).Error)
	admin.send(http.MethodDelete, path, "", nil, http.StatusOK)
	admin.send(http.MethodGet, path, "", nil, http.StatusNotFound)
	var stored model.Upload
	require.NoError(t, conn.First(&stored, storedDep.UploadID).Error)
	require.Equal(t, model.UploadStatusDeleted, stored.Status)
}

func computeTestNode(t *testing.T, name, nodeType string, ownerID uint64) fixtures.OpenFlareNode {
	t.Helper()
	token, err := identity.GenerateTokenString()
	require.NoError(t, err)
	return fixtures.OpenFlareNode{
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

func (client computeTestClient) expectAssignments(node fixtures.OpenFlareNode, ids ...uint) {
	client.t.Helper()
	assignments, err := cpcompute.ListAssignments(client.t.Context(), executorCtxFromNode(node))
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
	if node.NodeType == cpnode.OpenFlareComputeNodeType {
		path = fmt.Sprintf("/agent/compute/assignments?sha256=%x", digest)
	}
	result := client.send(http.MethodGet, path, "", nil, http.StatusOK)
	require.Equal(client.t, data, result.rec.Body.Bytes())
}
