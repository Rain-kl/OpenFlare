// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package custom_events

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var registerOnce sync.Once

func ensureRegistered() {
	registerOnce.Do(Register)
}

func setupPushIntegrationTest(t *testing.T) (*gorm.DB, func()) {
	t.Helper()

	dbConn, mr, cleanup := testhelper.SetupTestEnvironment(t)

	err := dbConn.AutoMigrate(
		&model.PushEvent{},
		&model.PushHistory{},
		&model.PushChannel{},
	)
	require.NoError(t, err)

	sysUser := &fixtures.User{
		ID:       999,
		Username: "system",
		Nickname: "系统",
		Password: "*",
		IsActive: true,
	}
	require.NoError(t, dbConn.Create(sysUser).Error)

	task.AsynqClient = asynq.NewClient(asynq.RedisClientOpt{Addr: mr.Addr()})
	task.RegisterHandler(push.SendNotificationTask, &push.PushHandler{})
	task.RegisterTaskMeta(push.SendNotificationMeta)

	ensureRegistered()

	require.NoError(t, push.SyncEvents(context.Background()))

	return dbConn, func() {
		cleanup()
		if task.AsynqClient != nil {
			task.AsynqClient.Close()
			task.AsynqClient = nil
		}
	}
}

func seedMockPushChannel(t *testing.T, dbConn *gorm.DB) *model.PushChannel {
	t.Helper()

	channel := &model.PushChannel{
		Name:    "mock_channel",
		Type:    "custom",
		URL:     "https://webhook.site/admin-login",
		Other:   `{"text": "$content"}`,
		Enabled: true,
	}
	require.NoError(t, dbConn.Create(channel).Error)
	return channel
}

func enablePushEvent(t *testing.T, dbConn *gorm.DB, eventKey, channelName string, targets []string) {
	t.Helper()

	var event model.PushEvent
	require.NoError(t, dbConn.Where("event_key = ?", eventKey).First(&event).Error)
	require.False(t, event.Enabled)

	event.Enabled = true
	event.Channels = []string{channelName}
	event.Targets = targets
	require.NoError(t, dbConn.Save(&event).Error)
}

func waitForAsyncTrigger(t *testing.T) {
	t.Helper()
	push.DefaultTrigger.Wait()
}

func countPushTasks(t *testing.T, dbConn *gorm.DB) int64 {
	t.Helper()

	var count int64
	require.NoError(t, dbConn.Model(&model.TaskExecution{}).
		Where("task_type = ?", push.SendNotificationTask).
		Count(&count).Error)
	return count
}

func TestAdminLoginPushIntegration(t *testing.T) {
	dbConn, cleanup := setupPushIntegrationTest(t)
	defer cleanup()

	channel := seedMockPushChannel(t, dbConn)
	defer dbConn.Delete(channel)

	enablePushEvent(t, dbConn, AdminLogin.Key, channel.Name, []string{"ops_team"})

	adminUser := &fixtures.User{
		ID:       1001,
		Username: "super_admin",
		IsAdmin:  true,
		IsActive: true,
	}
	require.NoError(t, dbConn.Create(adminUser).Error)
	adminRef := &listener.AdminUserRef{
		ID:       adminUser.ID,
		Username: adminUser.Username,
		IsAdmin:  adminUser.IsAdmin,
	}

	t.Run("admin login emits push task with user and ip", func(t *testing.T) {
		dbConn.Where("task_type = ?", push.SendNotificationTask).Delete(&model.TaskExecution{})

		listener.EmitAdminLoggedIn(context.Background(), adminRef, "203.0.113.42")
		waitForAsyncTrigger(t)

		var execution model.TaskExecution
		require.NoError(t, dbConn.Where("task_type = ?", push.SendNotificationTask).First(&execution).Error)

		var payload push.SendPayload
		require.NoError(t, json.Unmarshal([]byte(execution.Payload), &payload))

		assert.Equal(t, AdminLogin.Key, payload.EventKey)
		assert.Equal(t, "ops_team", payload.Target)
		assert.Equal(t, "Administrator login notification", payload.Body.Title)
		assert.Contains(t, payload.Body.Content, "super_admin")
		assert.Contains(t, payload.Body.Content, "203.0.113.42")
	})

	t.Run("non-admin login does not trigger push", func(t *testing.T) {
		dbConn.Where("task_type = ?", push.SendNotificationTask).Delete(&model.TaskExecution{})

		nonAdmin := &fixtures.User{
			ID:       2002,
			Username: "regular_user",
			IsAdmin:  false,
			IsActive: true,
		}
		require.NoError(t, dbConn.Create(nonAdmin).Error)

		listener.EmitAdminLoggedIn(context.Background(), &listener.AdminUserRef{
			ID:       nonAdmin.ID,
			Username: nonAdmin.Username,
			IsAdmin:  nonAdmin.IsAdmin,
		}, "198.51.100.1")
		waitForAsyncTrigger(t)

		assert.Equal(t, int64(0), countPushTasks(t, dbConn))
	})

	t.Run("disabled admin login event does not enqueue push", func(t *testing.T) {
		dbConn.Where("task_type = ?", push.SendNotificationTask).Delete(&model.TaskExecution{})

		var event model.PushEvent
		require.NoError(t, dbConn.Where("event_key = ?", AdminLogin.Key).First(&event).Error)
		event.Enabled = false
		require.NoError(t, dbConn.Save(&event).Error)
		store.DeleteActivePushEventCache(context.Background(), AdminLogin.Key)

		listener.EmitAdminLoggedIn(context.Background(), adminRef, "10.0.0.1")
		waitForAsyncTrigger(t)

		assert.Equal(t, int64(0), countPushTasks(t, dbConn))
	})
}

func TestNodeStatusPushIntegration(t *testing.T) {
	dbConn, cleanup := setupPushIntegrationTest(t)
	t.Cleanup(cleanup)
	t.Cleanup(push.DefaultTrigger.Wait)
	require.NoError(t, dbConn.AutoMigrate(&fixtures.OpenFlareNode{}, &fixtures.ConfigVersion{}))
	channel := seedMockPushChannel(t, dbConn)
	enablePushEvent(t, dbConn, nodeConnectionChanged.Key, channel.Name, nil)
	enablePushEvent(t, dbConn, nodeHealthChanged.Key, channel.Name, nil)

	ctx := context.Background()
	edge := cpnode.OpenFlareNode{
		NodeID: "status-edge", Name: "Test Edge", AccessToken: "test-edge-token",
		IP: "192.0.2.10", Engine: "pingora", NodeType: cpnode.OpenFlareEdgeNodeType, Status: "pending",
	}
	require.NoError(t, cpnode.CreateNode(ctx, &edge))
	heartbeat := func(health string) {
		t.Helper()
		_, err := agent.HeartbeatNode(ctx, &edge, protocol.NodePayload{
			SchemaVersion: protocol.EdgeSchemaVersion, AccessLogBatches: []protocol.AccessLogBatch{},
			IP: edge.IP, Engine: edge.Engine, Version: "4.1.0", ContractVersion: edgeconfig.ContractVersion,
			ConfigSyncVersion: protocol.EdgeConfigSyncVersion, EdgeStatus: health,
		})
		require.NoError(t, err)
		waitForAsyncTrigger(t)
	}
	for _, health := range []string{"healthy", "healthy", "unhealthy", "unhealthy", "healthy"} {
		heartbeat(health)
	}

	expired := time.Now().Add(-2 * cpnode.OpenFlareNodeHeartbeatTimeout)
	require.NoError(t, dbConn.Model(&fixtures.OpenFlareNode{}).Where("id = ?", edge.ID).UpdateColumn("last_seen_at", expired).Error)
	stop := node.StartConnectionMonitor(ctx)
	t.Cleanup(func() { assert.NoError(t, stop(ctx)) })
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		stored, err := cpnode.GetNodeByID(ctx, edge.ID)
		if assert.NoError(collect, err) {
			assert.Equal(collect, "offline", stored.Status)
		}
	}, 8*time.Second, 50*time.Millisecond)
	require.NoError(t, stop(ctx))
	waitForAsyncTrigger(t)
	heartbeat("healthy")

	expected := []struct{ key, previous, status string }{
		{nodeConnectionChanged.Key, "pending", "online"},
		{nodeHealthChanged.Key, "healthy", "unhealthy"},
		{nodeHealthChanged.Key, "unhealthy", "healthy"},
		{nodeConnectionChanged.Key, "online", "offline"},
		{nodeConnectionChanged.Key, "offline", "online"},
	}
	var executions []model.TaskExecution
	require.NoError(t, dbConn.Where("task_type = ?", push.SendNotificationTask).Order("id").Find(&executions).Error)
	require.Len(t, executions, len(expected))
	for index, want := range expected {
		var payload push.SendPayload
		require.NoError(t, json.Unmarshal([]byte(executions[index].Payload), &payload))
		assert.Equal(t, want.key, payload.EventKey)
		assert.Equal(t, edge.Name, payload.Body.Ext["node_name"])
		assert.Equal(t, want.previous, payload.Body.Ext["previous_status"])
		assert.Equal(t, want.status, payload.Body.Ext["status"])
		assert.Contains(t, payload.Body.Content, edge.NodeID)
		assert.Contains(t, payload.Body.Content, "from "+want.previous+" to "+want.status)
		assert.NotContains(t, payload.Body.Content, "{{")
	}
}
