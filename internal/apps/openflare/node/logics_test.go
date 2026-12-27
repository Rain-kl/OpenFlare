// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	infrasettings "github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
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
		&fixtures.OpenFlareNode{}, &fixtures.SystemProfile{},
		&fixtures.OpenFlareNodeTag{},
		&fixtures.OpenFlareNodeTagBinding{},
		&model.SystemConfig{},
		&fixtures.OpenFlareApplyLog{},
		&fixtures.Tunnel{},
		&fixtures.TunnelService{},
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
	assert.Equal(t, cpnode.DefaultTunnelIngressPort, view.TunnelIngressPort)
}

func TestDualStackAddressPublication(t *testing.T) {
	defer setupNodeTestDB(t)()
	ctx := t.Context()
	v4, v6 := "1.1.1.1", "2606:4700:4700::1111"
	n, err := CreateNode(ctx, Input{Name: "dual", IPv4Override: &v4, IPv6Override: &v6})
	require.NoError(t, err)
	require.Equal(t, v4, n.IP)
	conn := db.DB(ctx)
	require.NoError(t, conn.Model(&fixtures.OpenFlareNode{}).Where("id = ?", n.ID).Update("capabilities_json", `["listener_families","listener_ipv4"]`).Error)
	require.NoError(t, conn.Create(&fixtures.SystemProfile{NodeID: n.NodeID, IPv4: v4, IPv6: "2606:4700:4700::1001"}).Error)
	candidates, err := cpnode.ListDNSCandidates(ctx)
	require.NoError(t, err)
	require.Equal(t, v6, candidates[0].IPv6)
	auto := ""
	updated, err := UpdateNode(ctx, n.ID, Input{Name: n.Name, IPv6Override: &auto})
	require.NoError(t, err)
	require.Equal(t, v4, updated.IPv4Override)
	require.Equal(t, "2606:4700:4700::1001", updated.IPv6)
	candidates, err = cpnode.ListDNSCandidates(ctx)
	require.NoError(t, err)
	require.Empty(t, candidates[0].IPv6)
	require.Equal(t, "ipv6_not_listening", candidates[0].IPv6Issue)
	require.Equal(t, v4, candidates[0].IPv4)
	require.NoError(t, conn.Model(&fixtures.OpenFlareNode{}).Where("id = ?", n.ID).Update("capabilities_json", `["listener_families","listener_ipv4","listener_ipv6"]`).Error)
	candidates, err = cpnode.ListDNSCandidates(ctx)
	require.NoError(t, err)
	require.Equal(t, updated.IPv6, candidates[0].IPv6)
	_, err = UpdateNode(ctx, n.ID, Input{Name: n.Name, IP: v6, IPManualOverride: new(true)})
	require.NoError(t, err)
	unlocked, err := UpdateNode(ctx, n.ID, Input{Name: n.Name, IPManualOverride: new(false)})
	require.NoError(t, err)
	require.Equal(t, v4, unlocked.IPv4Override)
	require.Empty(t, unlocked.IPv6Override)
	require.Equal(t, updated.IPv6, unlocked.IP)
	require.False(t, unlocked.IPManualOverride)
	_, err = UpdateNode(ctx, n.ID, Input{Name: n.Name, IPv6Override: &v4})
	require.Error(t, err)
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
	_, err = cpnode.GetNodeByID(ctx, created.ID)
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
	require.NoError(t, db.DB(ctx).Create(&fixtures.OpenFlareApplyLog{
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
	savedToken, err := infrasettings.GetSystemConfigByKey(ctx, model.ConfigKeyAgentDiscoveryToken)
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
	record, err := cpnode.GetNodeByID(ctx, created.ID)
	require.NoError(t, err)
	record.CapabilitiesJSON = "[\"edge_self_update_v1\"]"
	require.NoError(t, cpnode.UpdateNodeFields(ctx, record, "capabilities_json"))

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
	assert.True(t, updated.RestartEdgeRequested)
}

func seedActiveConfigVersion(t *testing.T, ctx context.Context) {
	t.Helper()
	conn := db.DB(ctx)
	require.NotNil(t, conn)
	require.NoError(t, conn.AutoMigrate(&fixtures.ConfigVersion{}))
	require.NoError(t, conn.Create(&fixtures.ConfigVersion{
		Version:   "20260618-001",
		Checksum:  "abc123",
		IsActive:  true,
		CreatedBy: "test",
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
	require.NoError(t, conn.AutoMigrate(&fixtures.ConfigVersion{}))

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
	pending := &cpnode.OpenFlareNode{}
	assert.Equal(t, nodeStatusPending, computeNodeStatus(pending))

	online := &cpnode.OpenFlareNode{LastSeenAt: &now}
	assert.Equal(t, nodeStatusOnline, computeNodeStatus(online))

	// computeNodeStatus 使用默认阈值 60 秒
	offlineAt := now.Add(-61 * time.Second)
	offline := &cpnode.OpenFlareNode{LastSeenAt: &offlineAt}
	assert.Equal(t, nodeStatusOffline, computeNodeStatus(offline))
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRequestPingoraUpdatePinsLatestEdgeRelease(t *testing.T) {
	t.Cleanup(setupNodeTestDB(t))
	ctx := context.Background()
	created, err := CreateNode(ctx, Input{Name: "managed-edge"})
	require.NoError(t, err)
	_, err = RequestAgentUpdate(ctx, created.ID, AgentUpdateInput{})
	require.ErrorContains(t, err, errEdgeUpdateUnsupported)

	record, err := cpnode.GetNodeByID(ctx, created.ID)
	require.NoError(t, err)
	record.CapabilitiesJSON = "[\"edge_self_update_v1\"]"
	record.Version = "0.2.0-rc.1"
	require.NoError(t, cpnode.UpdateNodeFields(ctx, record, "capabilities_json", "version"))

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
	node := fixtures.OpenFlareNode{
		NodeID: "edge-l4-port", Name: "edge-l4-port", OwnerUserID: 7,
		NodeType: "edge_node", Engine: "pingora", TunnelIngressPort: 7443,
	}
	require.NoError(t, conn.Create(&node).Error)
	tun := fixtures.Tunnel{OwnerUserID: 7, TunnelID: "tun-port", Name: "tun-port", Enabled: true}
	require.NoError(t, conn.Create(&tun).Error)
	svc := fixtures.TunnelService{
		TunnelID: tun.ID, Name: "ssh", ServiceType: cptunnel.TunnelTransportTCP,
		EdgeNodeID: node.ID, ListenPort: 2222, TargetAddr: "127.0.0.1:22", Enabled: true,
	}
	require.NoError(t, conn.Create(&svc).Error)

	err := SetTunnelIngressPort(ctx, 7, node.ID, 2222)
	require.ErrorContains(t, err, errTunnelIngressPortConflict)

	require.NoError(t, SetTunnelIngressPort(ctx, 7, node.ID, 17443))

	main := uint(0)
	require.NoError(t, conn.Model(&tun).Update("region_id", main).Error)
	require.NoError(t, conn.Model(&svc).Updates(map[string]any{
		"edge_node_id": 0,
		"listen_port":  cpnode.DefaultTunnelIngressPort,
	}).Error)
	created, err := CreateNode(ctx, Input{Name: "new-edge", OwnerUserID: 7})
	require.NoError(t, err)
	require.Zero(t, created.TunnelIngressPort)
}
