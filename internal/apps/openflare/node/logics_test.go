// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package node

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setReleaseHTTPClientForTest(client *http.Client) *http.Client {
	previous := releaseHTTPClient
	releaseHTTPClient = client
	return previous
}

func setupNodeTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&model.OpenFlareNode{},
		&model.OpenFlareNodeTag{},
		&model.OpenFlareNodeTagBinding{},
		&model.SystemConfig{},
		&model.OpenFlareApplyLog{},
	))

	db.SetDB(sqliteDB)
	testhelper.SetupLogStoresForTest(t)

	return func() {
		db.SetDB(nil)
	}
}

func TestCreateEdgeNode(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	view, err := CreateNode(ctx, Input{
		Name:              "edge-1",
		IP:                "10.0.0.1",
		AutoUpdateEnabled: true,
	})
	require.NoError(t, err)
	assert.NotZero(t, view.ID)
	assert.True(t, strings.HasPrefix(view.NodeID, "node-"))
	assert.Len(t, view.AccessToken, 32)
	assert.Equal(t, "edge_node", view.NodeType)
	assert.Equal(t, nodeStatusPending, view.Status)
	assert.True(t, view.AutoUpdateEnabled)
}

func TestComputeConnectionSettings(t *testing.T) {
	t.Cleanup(setupNodeTestDB(t))
	ctx := t.Context()
	require.NoError(t, db.DB(ctx).AutoMigrate(&model.TunnelRelayPool{}))
	pool := model.TunnelRelayPool{PoolKey: "compute", Name: "Compute"}
	require.NoError(t, repository.CreateTunnelRelayPool(ctx, &pool))

	relay := model.ComputePathKindRelay
	input := Input{Name: "compute-1", NodeType: model.OpenFlareComputeNodeType, ComputeConnectionMode: &relay}
	_, err := CreateNode(ctx, input)
	require.ErrorContains(t, err, errComputeRelayPoolRequired)
	unknown := pool.ID + 1
	input.ComputeRelayPoolID = &unknown
	_, err = CreateNode(ctx, input)
	require.ErrorContains(t, err, errComputeRelayPoolInvalid)

	input.ComputeRelayPoolID = &pool.ID
	created, err := CreateNode(ctx, input)
	require.NoError(t, err)
	require.Equal(t, relay, created.ComputeConnectionMode)
	require.Equal(t, pool.ID, created.ComputeRelayPoolID)

	local := model.ComputePathKindLocalUnix
	updated, err := UpdateNode(ctx, created.ID, Input{Name: created.Name, ComputeConnectionMode: &local})
	require.NoError(t, err)
	require.Equal(t, local, updated.ComputeConnectionMode)
	require.Zero(t, updated.ComputeRelayPoolID)
	stored, err := repository.GetOpenFlareNodeByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, model.ComputeConnectionMode(local), stored.ComputeConnectionMode)
	require.Zero(t, stored.ComputeRelayPoolID)
}

func TestCreateNodeDefaultsToEdgeNode(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	view, err := CreateNode(ctx, Input{
		Name:     "edge-default-1",
		NodeType: "edge_node",
	})
	require.NoError(t, err)
	assert.Equal(t, "edge_node", view.NodeType)
	assert.NotEmpty(t, view.AccessToken)
}

func TestCreateNodeRequiresName(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	_, err := CreateNode(ctx, Input{IP: "10.0.0.2"})
	require.Error(t, err)
	assert.Equal(t, errNodeNameRequired, err.Error())
}

func TestUpdateNode(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateNode(ctx, Input{Name: "edge-update"})
	require.NoError(t, err)

	updated, err := UpdateNode(ctx, created.ID, Input{
		Name:              "edge-updated",
		IP:                "192.168.1.10",
		AutoUpdateEnabled: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "edge-updated", updated.Name)
	assert.Equal(t, "192.168.1.10", updated.IP)
	assert.True(t, updated.AutoUpdateEnabled)
}

func TestUpdateNodeDispatchesCloudflareSyncWhenIPChanges(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()
	created, err := CreateNode(ctx, Input{Name: "edge-update", IP: "192.0.2.10"})
	require.NoError(t, err)

	var dispatchedNodeID uint
	restore := cf.SetDispatchTaskForTest(func(_ context.Context, taskType string, payload []byte, _ string) (string, error) {
		assert.Equal(t, cf.TaskTypeSyncByNode, taskType)
		assert.Contains(t, string(payload), `"node_id":`)
		dispatchedNodeID = created.ID
		return "task-1", nil
	})
	defer restore()

	_, err = UpdateNode(ctx, created.ID, Input{Name: "edge-update", IP: "192.0.2.11"})
	require.NoError(t, err)
	assert.Equal(t, created.ID, dispatchedNodeID)
}

func TestDeleteNode(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateNode(ctx, Input{Name: "edge-delete"})
	require.NoError(t, err)

	require.NoError(t, DeleteNode(ctx, created.ID))
	_, err = repository.GetOpenFlareNodeByID(ctx, created.ID)
	require.Error(t, err)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestListNodesWithApplyLogMetadata(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateNode(ctx, Input{Name: "edge-list"})
	require.NoError(t, err)

	applyAt := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, db.DB(ctx).Create(&model.OpenFlareApplyLog{
		NodeID:              created.NodeID,
		Version:             "20260618-001",
		Result:              "success",
		Message:             "ok",
		Checksum:            "checksum-1",
		MainConfigChecksum:  "main-1",
		RouteConfigChecksum: "route-1",
		SupportFileCount:    3,
		CreatedAt:           applyAt,
	}).Error)

	views, err := ListNodes(ctx)
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.Equal(t, "success", views[0].LatestApplyResult)
	assert.Equal(t, "checksum-1", views[0].LatestApplyChecksum)
	assert.Equal(t, 3, views[0].LatestSupportFileCount)
	require.NotNil(t, views[0].LatestApplyAt)
	assert.Equal(t, applyAt, views[0].LatestApplyAt.UTC())
}

func TestBootstrapTokenLifecycle(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	first, err := GetBootstrapToken(ctx)
	require.NoError(t, err)
	assert.Len(t, first.DiscoveryToken, 32)

	second, err := GetBootstrapToken(ctx)
	require.NoError(t, err)
	assert.Equal(t, first.DiscoveryToken, second.DiscoveryToken)

	rotated, err := RotateBootstrapToken(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, first.DiscoveryToken, rotated.DiscoveryToken)
	// 验证令牌已保存到 SystemConfig
	savedToken, err := repository.GetSystemConfigByKey(ctx, model.ConfigKeyAgentDiscoveryToken)
	require.NoError(t, err)
	assert.Equal(t, rotated.DiscoveryToken, savedToken.Value)
}

func TestValidateDiscoveryToken(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	bootstrap, err := GetBootstrapToken(ctx)
	require.NoError(t, err)

	require.NoError(t, ValidateDiscoveryToken(ctx, bootstrap.DiscoveryToken))
	require.Error(t, ValidateDiscoveryToken(ctx, "invalid-token"))
	require.Error(t, ValidateDiscoveryToken(ctx, ""))
	require.Error(t, ValidateDiscoveryToken(ctx, bootstrap.DiscoveryToken[:len(bootstrap.DiscoveryToken)-1]+"x"))
}

func TestRequestAgentUpdateWithPreviewTag(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateNode(ctx, Input{Name: "edge-update-agent", NodeType: "edge_node"})
	require.NoError(t, err)
	record, err := repository.GetOpenFlareNodeByID(ctx, created.ID)
	require.NoError(t, err)
	record.CapabilitiesJSON = "[\"edge_self_update_v1\"]"
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, record, "capabilities_json"))

	originalClient := setReleaseHTTPClientForTest(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			expected := "https://api.github.com/repos/Rain-kl/OpenFlare/releases/tags/edge-v0.5.0-rc.1"
			require.Equal(t, expected, req.URL.String())
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"tag_name":"edge-v0.5.0-rc.1","prerelease":true,"assets":[{"name":"openflare-edge_edge-v0.5.0-rc.1_linux_amd64.tar.gz"}]}`)),
			}, nil
		}),
	})
	t.Cleanup(func() {
		setReleaseHTTPClientForTest(originalClient)
	})

	updated, err := RequestAgentUpdate(ctx, created.ID, AgentUpdateInput{
		Channel: "preview",
		TagName: "edge-v0.5.0-rc.1",
	})
	require.NoError(t, err)
	assert.True(t, updated.UpdateRequested)
	assert.Equal(t, "preview", updated.UpdateChannel)
	assert.Equal(t, "edge-v0.5.0-rc.1", updated.UpdateTag)
}

func TestRequestEdgeRestart(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateNode(ctx, Input{Name: "edge-restart"})
	require.NoError(t, err)

	updated, err := RequestEdgeRestart(ctx, created.ID)
	require.NoError(t, err)
	assert.True(t, updated.RestartOpenrestyRequested)
}

func seedActiveConfigVersion(t *testing.T, ctx context.Context) {
	t.Helper()
	conn := db.DB(ctx)
	require.NotNil(t, conn)
	require.NoError(t, conn.AutoMigrate(&model.ConfigVersion{}))
	require.NoError(t, conn.Create(&model.ConfigVersion{
		Version:        "20260618-001",
		SnapshotJSON:   `{}`,
		RenderedConfig: `server {}`,
		Checksum:       "abc123",
		IsActive:       true,
		CreatedBy:      "test",
	}).Error)
}

func TestRequestForceSyncRequiresWebSocket(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()
	seedActiveConfigVersion(t, ctx)

	created, err := CreateNode(ctx, Input{Name: "edge-sync"})
	require.NoError(t, err)

	_, err = RequestForceSync(ctx, created.ID)
	require.Error(t, err)
	assert.Equal(t, errNodeForceSyncFailed, err.Error())
}

func TestRequestForceSyncRequiresActiveConfig(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()
	conn := db.DB(ctx)
	require.NotNil(t, conn)
	require.NoError(t, conn.AutoMigrate(&model.ConfigVersion{}))

	created, err := CreateNode(ctx, Input{Name: "edge-sync-active"})
	require.NoError(t, err)

	_, err = RequestForceSync(ctx, created.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), errNoActiveConfigVersion)
}

func TestGetObservabilityStub(t *testing.T) {
	cleanup := setupNodeTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateNode(ctx, Input{Name: "edge-obs"})
	require.NoError(t, err)

	view, err := GetObservability(ctx, created.ID, ObservabilityQuery{Hours: 24, Limit: 50})
	require.NoError(t, err)
	assert.Equal(t, created.NodeID, view.NodeID)
	assert.Empty(t, view.MetricSnapshots)
}

func TestComputeNodeStatus(t *testing.T) {
	now := time.Now()
	pending := &model.OpenFlareNode{}
	assert.Equal(t, nodeStatusPending, computeNodeStatus(pending))

	online := &model.OpenFlareNode{LastSeenAt: &now}
	assert.Equal(t, nodeStatusOnline, computeNodeStatus(online))

	// computeNodeStatus 使用默认阈值 60 秒
	offlineAt := now.Add(-61 * time.Second)
	offline := &model.OpenFlareNode{LastSeenAt: &offlineAt}
	assert.Equal(t, nodeStatusOffline, computeNodeStatus(offline))
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		local    string
		remote   string
		expected int
	}{
		{"v3.0.0-beta", "v3.0.0-beta.1", -1},
		{"v3.0.0-beta", "v3.0.0", -1},
		{"v3.0.0-beta.1", "v3.0.0", -1},
		{"dev", "v3.0.0", -1},
		{"v3.0.0", "v3.0.0", 0},
		{"v3.0.0", "v2.9.9", 1},
		{"v3.0.0", "v3.0.1", -1},
		{"v3.0.0-beta.1", "v3.0.0-beta.2", -1},
		{"v3.0.0-beta.11", "v3.0.0-beta.2", 1},
	}

	for _, tt := range tests {
		t.Run(tt.local+"_vs_"+tt.remote, func(t *testing.T) {
			res := compareVersions(tt.local, tt.remote)
			assert.Equal(t, tt.expected, res)
		})
	}
}

func TestRequestPingoraUpdatePinsLatestEdgeRelease(t *testing.T) {
	t.Cleanup(setupNodeTestDB(t))
	ctx := context.Background()
	created, err := CreateNode(ctx, Input{Name: "managed-edge"})
	require.NoError(t, err)
	_, err = RequestAgentUpdate(ctx, created.ID, AgentUpdateInput{})
	require.ErrorContains(t, err, errEdgeUpdateUnsupported)

	record, err := repository.GetOpenFlareNodeByID(ctx, created.ID)
	require.NoError(t, err)
	record.CapabilitiesJSON = "[\"edge_self_update_v1\"]"
	record.Version = "0.2.0-rc.1"
	require.NoError(t, repository.UpdateOpenFlareNodeFields(ctx, record, "capabilities_json", "version"))

	original := setReleaseHTTPClientForTest(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "https://api.github.com/repos/Rain-kl/OpenFlare/releases?per_page=100", req.URL.String())
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[
			{"tag_name":"v99.0.0","assets":[{"name":"openflare-relay-linux-amd64"}]},
			{"tag_name":"edge-v0.1.9","assets":[{"name":"openflare-edge_edge-v0.1.9_linux_amd64.tar.gz"}]},
			{"tag_name":"edge-v0.3.0","draft":true,"assets":[{"name":"openflare-edge_edge-v0.3.0_linux_amd64.tar.gz"}]},
			{"tag_name":"edge-v0.3.0-rc.1","prerelease":true,"assets":[{"name":"openflare-edge_edge-v0.3.0-rc.1_linux_amd64.tar.gz"}]},
			{"tag_name":"edge-v0.2.0","assets":[{"name":"openflare-edge_edge-v0.2.0_linux_amd64.tar.gz"}]}
		]`))}, nil
	})})
	t.Cleanup(func() { setReleaseHTTPClientForTest(original) })

	release, err := GetAgentRelease(ctx, created.ID, "stable")
	require.NoError(t, err)
	assert.Equal(t, "edge-v0.2.0", release.TagName)
	assert.True(t, release.HasUpdate)

	updated, err := RequestAgentUpdate(ctx, created.ID, AgentUpdateInput{})
	require.NoError(t, err)
	assert.True(t, updated.UpdateRequested)
	assert.True(t, updated.EdgeUpdateSupported)
	assert.Equal(t, "edge-v0.2.0", updated.UpdateTag)

	settings, err := UpdateNode(ctx, created.ID, Input{Name: created.Name, AutoUpdateEnabled: true})
	require.NoError(t, err)
	assert.True(t, settings.AutoUpdateEnabled)
	assert.Equal(t, updated.UpdateTag, settings.UpdateTag)
}

func TestFetchLatestEdgeReleaseFindsStableAfterCanaryPage(t *testing.T) {
	preview := `{"tag_name":"edge-v0.2.0-canary.1","prerelease":true,"assets":[{"name":"openflare-edge_edge-v0.2.0-canary.1_linux_amd64.tar.gz"}]}`
	previewPage := "[" + strings.Repeat(preview+",", edgeReleasePageSize-1) + preview + "]"
	stablePage := `[{"tag_name":"edge-v0.1.6","assets":[{"name":"openflare-edge_edge-v0.1.6_linux_amd64.tar.gz"}]}]`
	var pages []string
	original := setReleaseHTTPClientForTest(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		page := req.URL.Query().Get("page")
		pages = append(pages, page)
		response := previewPage
		if page != "" {
			require.Equal(t, "2", page)
			response = stablePage
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, nil
	})})
	t.Cleanup(func() { setReleaseHTTPClientForTest(original) })
	release, err := fetchLatestEdgeRelease(context.Background(), "Rain-kl/OpenFlare", releaseChannelStable)
	require.NoError(t, err)
	require.NotNil(t, release)
	assert.Equal(t, "edge-v0.1.6", release.TagName)
	assert.Equal(t, []string{"", "2"}, pages)
}

func TestSetTunnelIngressPortRejectsL4Conflict(t *testing.T) {
	t.Cleanup(setupNodeTestDB(t))
	ctx := context.Background()
	conn := db.DB(ctx)
	require.NotNil(t, conn)
	require.NoError(t, conn.AutoMigrate(&model.Tunnel{}, &model.TunnelService{}))

	node := model.OpenFlareNode{
		NodeID: "edge-l4-port", Name: "edge-l4-port", OwnerUserID: 7,
		NodeType: "edge_node", Engine: "pingora", TunnelIngressPort: 7443,
	}
	require.NoError(t, conn.Create(&node).Error)
	tun := model.Tunnel{OwnerUserID: 7, TunnelID: "tun-port", Name: "tun-port", Enabled: true}
	require.NoError(t, conn.Create(&tun).Error)
	svc := model.TunnelService{
		TunnelID: tun.ID, Name: "ssh", ServiceType: model.TunnelTransportTCP,
		EdgeNodeID: node.ID, ListenPort: 2222, TargetAddr: "127.0.0.1:22", Enabled: true,
	}
	require.NoError(t, conn.Create(&svc).Error)

	err := SetTunnelIngressPort(ctx, 7, node.ID, 2222)
	require.ErrorContains(t, err, errTunnelIngressPortConflict)

	require.NoError(t, SetTunnelIngressPort(ctx, 7, node.ID, 17443))
}
