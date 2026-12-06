// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	pkgpush "github.com/Rain-kl/OpenFlare/pkg/push"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var adminLoginEvent = EventMetadata{
	Key:  "admin_login",
	Name: "Administrator login",
	DefaultTemplate: NotificationMessage{
		Title:   "Administrator login notification",
		Content: "Administrator {{user.username}} signed in at {{time}} from IP {{ip}}.",
		Level:   "INFO",
	},
	Description: "Triggered when an administrator signs in successfully",
}

// mockPusher mock implementation of pkgpush.Pusher
type mockPusher struct {
	mu       sync.Mutex
	sentBody map[string]any
	sentTgt  string
}

func (m *mockPusher) Send(_ context.Context, _ pkgpush.Config, target string, body map[string]any, _ string, _ map[string]any) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sentBody = body
	m.sentTgt = target
	return "", nil
}

func (m *mockPusher) ValidateConfig(_ pkgpush.Config) error {
	return nil
}

func setupPushTest(t *testing.T) (*gorm.DB, *miniredis.Miniredis, func()) {
	t.Helper()

	origEvents := snapshotBuiltInEvents()
	t.Cleanup(func() {
		builtInEventsMu.Lock()
		BuiltInEvents = origEvents
		builtInEventsMu.Unlock()
	})
	RegisterBuiltInEvent(adminLoginEvent)

	dbConn, mr, cleanup := testhelper.SetupTestEnvironment(t)

	err := dbConn.AutoMigrate(&model.PushEvent{}, &model.PushHistory{}, &fixtures.User{}, &model.PushChannel{}, &model.SystemConfig{})
	require.NoError(t, err)

	sysUser := &fixtures.User{
		ID:       999,
		Username: "system",
		Nickname: "系统",
		Password: "*",
		IsActive: true,
	}
	err = dbConn.Create(sysUser).Error
	require.NoError(t, err)

	task.AsynqClient = asynq.NewClient(asynq.RedisClientOpt{
		Addr: mr.Addr(),
	})

	task.RegisterHandler(SendNotificationTask, &PushHandler{})
	task.RegisterTaskMeta(SendNotificationMeta)

	return dbConn, mr, func() {
		DefaultTrigger.Wait()
		cleanup()
		if task.AsynqClient != nil {
			_ = task.AsynqClient.Close()
			task.AsynqClient = nil
		}
	}
}

func setupTestRouter(authUser *identity.User) *gin.Engine {
	r := testhelper.NewTestGinEngine()
	adminGroup := r.Group("/api/v1/admin/push")

	adminGroup.Use(func(c *gin.Context) {
		if authUser != nil {
			oauth.SetToContext(c, "user_obj", authUser)
		}
		c.Next()
	})

	adminGroup.GET("/events", ListEvents)
	adminGroup.GET("/events/builtin", ListBuiltInEvents)
	adminGroup.POST("/events", CreateEvent)
	adminGroup.PUT("/events/:id", UpdateEvent)
	adminGroup.DELETE("/events/:id", DeleteEvent)
	adminGroup.POST("/events/:id/toggle", ToggleEvent)
	adminGroup.GET("/histories", ListHistories)
	adminGroup.POST("/test", TestPush)
	adminGroup.GET("/channels/definitions", ListChannelDefinitions)
	adminGroup.GET("/channels", ListChannels)
	adminGroup.POST("/channels", CreateChannel)
	adminGroup.PUT("/channels/:id", UpdateChannel)
	adminGroup.DELETE("/channels/:id", DeleteChannel)
	adminGroup.POST("/channels/test", TestChannel)

	return r
}

func TestSyncEventsAndIdempotentRegistration(t *testing.T) {
	dbConn, _, cleanup := setupPushTest(t)
	defer cleanup()

	// Duplicate key registration must update in place rather than appending duplicates.
	RegisterBuiltInEvent(adminLoginEvent)
	assert.Len(t, snapshotBuiltInEvents(), 1)

	require.NoError(t, SyncEvents(context.Background()))

	var event model.PushEvent
	require.NoError(t, dbConn.Where("event_key = ?", "admin_login").First(&event).Error)
	assert.Equal(t, adminLoginEvent.Name, event.Name)
	assert.False(t, event.Enabled)

	var defaultMsg NotificationMessage
	require.NoError(t, json.Unmarshal([]byte(event.Template), &defaultMsg))
	assert.Equal(t, adminLoginEvent.DefaultTemplate.Title, defaultMsg.Title)
	assert.Equal(t, adminLoginEvent.DefaultTemplate.Content, defaultMsg.Content)
}

func TestEventTrigger(t *testing.T) {
	dbConn, _, cleanup := setupPushTest(t)
	defer cleanup()

	require.NoError(t, SyncEvents(context.Background()))

	t.Run("trigger disabled event silently ignored", func(t *testing.T) {
		body := map[string]any{
			"user": map[string]any{"username": "test_admin"},
			"ip":   "127.0.0.1",
		}
		DefaultTrigger.Trigger(context.Background(), adminLoginEvent, body)
		DefaultTrigger.Wait()

		var count int64
		dbConn.Model(&model.TaskExecution{}).Count(&count)
		assert.Equal(t, int64(0), count)
	})

	t.Run("trigger enabled event enqueues task", func(t *testing.T) {
		customChan := &model.PushChannel{
			Name:    "mock_channel",
			Type:    "custom",
			URL:     "https://webhook.site/trigger",
			Other:   `{"text": "$content"}`,
			Enabled: true,
		}
		require.NoError(t, dbConn.Create(customChan).Error)
		defer dbConn.Delete(customChan)

		var event model.PushEvent
		require.NoError(t, dbConn.Where("event_key = ?", "admin_login").First(&event).Error)

		event.Enabled = true
		event.Channels = []string{"mock_channel"}
		event.Targets = []string{"admin_user"}
		require.NoError(t, dbConn.Save(&event).Error)
		store.DeleteActivePushEventCache(context.Background(), "admin_login")

		body := map[string]any{
			"user": map[string]any{
				"username": "super_admin",
			},
			"ip":   "1.1.1.1",
			"time": "2026-06-14 18:00:00",
		}
		DefaultTrigger.Trigger(context.Background(), adminLoginEvent, body)
		DefaultTrigger.Wait()

		var execution model.TaskExecution
		require.NoError(t, dbConn.Where("task_type = ?", SendNotificationTask).First(&execution).Error)

		var payload SendPayload
		require.NoError(t, json.Unmarshal([]byte(execution.Payload), &payload))
		assert.Equal(t, "admin_login", payload.EventKey)
		assert.Equal(t, "custom", payload.Config.Channel)
		assert.Equal(t, "https://webhook.site/trigger", payload.Config.URL)
		assert.Equal(t, "admin_user", payload.Target)
		assert.Equal(t, adminLoginEvent.DefaultTemplate.Title, payload.Body.Title)
		assert.Contains(t, payload.Body.Content, "super_admin")
		assert.Contains(t, payload.Body.Content, "1.1.1.1")
	})

	t.Run("trigger without user injects virtual system user", func(t *testing.T) {
		customChan := &model.PushChannel{
			Name:    "mock_channel",
			Type:    "custom",
			URL:     "https://webhook.site/trigger",
			Other:   `{"text": "$content"}`,
			Enabled: true,
		}
		require.NoError(t, dbConn.Create(customChan).Error)
		defer dbConn.Delete(customChan)

		var event model.PushEvent
		require.NoError(t, dbConn.Where("event_key = ?", "admin_login").First(&event).Error)

		dbConn.Where("task_type = ?", SendNotificationTask).Delete(&model.TaskExecution{})

		event.Enabled = true
		event.Channels = []string{"mock_channel"}
		event.Targets = []string{"user.username"}
		require.NoError(t, dbConn.Save(&event).Error)
		store.DeleteActivePushEventCache(context.Background(), "admin_login")

		DefaultTrigger.Trigger(context.Background(), adminLoginEvent, nil)
		DefaultTrigger.Wait()

		var execution model.TaskExecution
		require.NoError(t, dbConn.Where("task_type = ?", SendNotificationTask).First(&execution).Error)

		var payload SendPayload
		require.NoError(t, json.Unmarshal([]byte(execution.Payload), &payload))
		assert.Equal(t, "system", payload.Target)
		assert.Contains(t, payload.Body.Content, "system")
	})
}

func TestPushHandler(t *testing.T) {
	dbConn, _, cleanup := setupPushTest(t)
	defer cleanup()

	mPusher := &mockPusher{}
	pkgpush.Register("mock_channel", mPusher)

	handler := &PushHandler{}

	payload := SendPayload{
		EventKey: "admin_login",
		Config: pkgpush.Config{
			Channel: "mock_channel",
			URL:     "http://mock-url",
		},
		Target: "admin_user",
		Body: NotificationMessage{
			Title:   "Structured Alert",
			Content: "Hello World",
			Level:   "WARNING",
			Ext:     map[string]any{"extra_val": 42},
		},
	}
	payloadBytes, err := json.Marshal(payload)
	require.NoError(t, err)

	t.Run("validate payload", func(t *testing.T) {
		validated, valErr := handler.ValidatePayload(payloadBytes)
		require.NoError(t, valErr)
		assert.NotEmpty(t, validated)
	})

	t.Run("execute task successfully", func(t *testing.T) {
		res, execErr := handler.Execute(context.Background(), payloadBytes)
		require.NoError(t, execErr)
		assert.Contains(t, res.Message, "Notification sent")

		mPusher.mu.Lock()
		assert.Equal(t, "admin_user", mPusher.sentTgt)
		assert.Equal(t, "Structured Alert", mPusher.sentBody["title"])
		assert.Equal(t, "Hello World", mPusher.sentBody["content"])
		assert.Equal(t, "WARNING", mPusher.sentBody["level"])
		assert.InDelta(t, float64(42), mPusher.sentBody["extra_val"], 1e-9)
		mPusher.mu.Unlock()

		var history model.PushHistory
		require.NoError(t, dbConn.First(&history).Error)
		assert.Equal(t, "admin_login", history.EventKey)
		assert.Equal(t, "mock_channel", history.Channel)
		assert.Equal(t, "success", history.Status)
		assert.Equal(t, "Structured Alert", history.Title)
	})
}

func TestPushRouters(t *testing.T) {
	dbConn, _, cleanup := setupPushTest(t)
	defer cleanup()

	adminUser := &identity.User{ID: 1001, Username: "admin", IsAdmin: true}
	r := setupTestRouter(adminUser)

	require.NoError(t, SyncEvents(context.Background()))

	t.Run("list events", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/api/v1/admin/push/events", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data []model.PushEvent `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Len(t, resp.Data, 1)
		assert.Equal(t, "admin_login", resp.Data[0].EventKey)
	})

	t.Run("toggle event status and error boundaries", func(t *testing.T) {
		var event model.PushEvent
		require.NoError(t, dbConn.First(&event).Error)

		// Reject enabling without channels.
		req, _ := http.NewRequest("POST", "/api/v1/admin/push/events/"+strconv.FormatUint(event.ID, 10)+"/toggle", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)

		// Zero or missing ID rejects cleanly.
		wZero := httptest.NewRecorder()
		reqZero, _ := http.NewRequest("POST", "/api/v1/admin/push/events/0/toggle", nil)
		r.ServeHTTP(wZero, reqZero)
		assert.Equal(t, http.StatusBadRequest, wZero.Code)

		wMissing := httptest.NewRecorder()
		reqMissing, _ := http.NewRequest("POST", "/api/v1/admin/push/events/999999/toggle", nil)
		r.ServeHTTP(wMissing, reqMissing)
		assert.Equal(t, http.StatusNotFound, wMissing.Code)

		event.Channels = []string{"email"}
		require.NoError(t, dbConn.Save(&event).Error)
		store.DeleteActivePushEventCache(context.Background(), event.EventKey)

		req2, _ := http.NewRequest("POST", "/api/v1/admin/push/events/"+strconv.FormatUint(event.ID, 10)+"/toggle", nil)
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)
		assert.Equal(t, http.StatusOK, w2.Code)

		var updated model.PushEvent
		require.NoError(t, dbConn.First(&updated, event.ID).Error)
		assert.True(t, updated.Enabled)
	})

	t.Run("update event", func(t *testing.T) {
		var event model.PushEvent
		require.NoError(t, dbConn.First(&event).Error)

		updateReq := UpdateEventRequest{
			Channels: []string{"email"},
			Targets:  []string{"user@test.com"},
			Template: `{"title": "Custom Login Alert", "content": "Alert", "level": "WARNING"}`,
			Enabled:  true,
		}
		bodyBytes, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest("PUT", "/api/v1/admin/push/events/"+strconv.FormatUint(event.ID, 10), bytes.NewBuffer(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var updated model.PushEvent
		require.NoError(t, dbConn.First(&updated, event.ID).Error)
		assert.Equal(t, []string{"email"}, updated.Channels)
		assert.Equal(t, []string{"user@test.com"}, updated.Targets)
		assert.Contains(t, updated.Template, "Custom Login Alert")
	})

	t.Run("list push histories", func(t *testing.T) {
		hist := model.PushHistory{
			EventKey: "admin_login",
			Channel:  "email",
			Target:   "user@test.com",
			Title:    "Custom Login Alert",
			Content:  "Alert",
			Level:    "WARNING",
			Status:   "success",
		}
		require.NoError(t, dbConn.Create(&hist).Error)

		req, _ := http.NewRequest("GET", "/api/v1/admin/push/histories?page=1&page_size=10", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data pushHistoriesResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, int64(1), resp.Data.Total)
		assert.Len(t, resp.Data.Results, 1)
	})

	t.Run("test push endpoint", func(t *testing.T) {
		mPusher := &mockPusher{}
		pkgpush.Register("test_channel", mPusher)

		testReq := TestPushRequest{
			Config: pkgpush.Config{
				Channel: "test_channel",
				URL:     "http://test-url",
			},
			Target: "test_target",
		}
		bodyBytes, _ := json.Marshal(testReq)
		req, _ := http.NewRequest("POST", "/api/v1/admin/push/test", bytes.NewBuffer(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("list built-in events", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/api/v1/admin/push/events/builtin", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data []EventMetadata `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.NotEmpty(t, resp.Data)
	})

	t.Run("create and delete push event with validation", func(t *testing.T) {
		dbConn.Where("event_key = ?", "admin_login").Delete(&model.PushEvent{})

		// Reject invalid JSON template cleanly with 400.
		badTemplateBody, _ := json.Marshal(CreateEventRequest{
			EventKey: "admin_login",
			Template: "{not-json",
		})
		badReq, _ := http.NewRequest("POST", "/api/v1/admin/push/events", bytes.NewBuffer(badTemplateBody))
		badReq.Header.Set("Content-Type", "application/json")
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, badReq)
		assert.Equal(t, http.StatusBadRequest, wBad.Code)

		createReq := CreateEventRequest{
			EventKey: "admin_login",
			Channels: []string{"email"},
			Targets:  []string{"admin@test.com"},
			Enabled:  true,
		}
		bodyBytes, _ := json.Marshal(createReq)
		req, _ := http.NewRequest("POST", "/api/v1/admin/push/events", bytes.NewBuffer(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)

		var event model.PushEvent
		require.NoError(t, dbConn.Where("event_key = ?", "admin_login").First(&event).Error)
		assert.Equal(t, "admin_login", event.EventKey)
		assert.True(t, event.Enabled)

		// Duplicate create rejects with 400.
		w2 := httptest.NewRecorder()
		req2, _ := http.NewRequest("POST", "/api/v1/admin/push/events", bytes.NewBuffer(bodyBytes))
		req2.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w2, req2)
		assert.Equal(t, http.StatusBadRequest, w2.Code)

		// Delete event.
		w3 := httptest.NewRecorder()
		req3, _ := http.NewRequest("DELETE", "/api/v1/admin/push/events/"+strconv.FormatUint(event.ID, 10), nil)
		r.ServeHTTP(w3, req3)
		assert.Equal(t, http.StatusOK, w3.Code)

		var count int64
		dbConn.Model(&model.PushEvent{}).Where("event_key = ?", "admin_login").Count(&count)
		assert.Equal(t, int64(0), count)
	})
}

func TestResolveTarget(t *testing.T) {
	dbConn, _, cleanup := setupPushTest(t)
	defer cleanup()

	testUser := &fixtures.User{
		ID:       9999,
		Username: "target_user",
		Email:    "target@test.com",
		IsAdmin:  false,
	}
	require.NoError(t, dbConn.Create(testUser).Error)

	adminUser := &fixtures.User{
		ID:       8888,
		Username: "admin_user",
		Email:    "admin@test.com",
		IsAdmin:  true,
	}
	require.NoError(t, dbConn.Create(adminUser).Error)

	flatBody := map[string]any{
		"user.id":       float64(9999),
		"user.username": "target_user",
		"user.email":    "target@test.com",
	}
	ctx := context.Background()

	for index, username := range []string{"System", "Система"} {
		t.Run("translated system label is an ordinary username/"+username, func(t *testing.T) {
			user := fixtures.User{
				ID:       uint64(20000 + index),
				Username: username,
				Email:    "ordinary_" + strconv.Itoa(index) + "@example.invalid",
			}
			require.NoError(t, dbConn.Create(&user).Error)
			for _, target := range []string{username, "user.username"} {
				body := map[string]any{"user.username": username}
				if got := resolveTarget(ctx, target, body, channelEmail); got != user.Email {
					t.Errorf("resolveTarget(%q, username=%q, email) = %q, want %q", target, username, got, user.Email)
				}
			}
		})
	}

	assert.Equal(t, "target@test.com", resolveTarget(ctx, "user.id", flatBody, "email"))
	assert.Equal(t, "target@test.com", resolveTarget(ctx, "user.username", flatBody, "email"))
	assert.Equal(t, "target@test.com", resolveTarget(ctx, "user.email", flatBody, "email"))
	assert.Equal(t, "target@test.com", resolveTarget(ctx, "9999", flatBody, "email"))
	assert.Equal(t, "target@test.com", resolveTarget(ctx, "target_user", flatBody, "email"))
	assert.Equal(t, "fixed@example.com", resolveTarget(ctx, "fixed@example.com", flatBody, "email"))
	assert.Equal(t, "target_user", resolveTarget(ctx, "target_user", flatBody, "lark"))
	assert.Equal(t, "non_exist_user", resolveTarget(ctx, "non_exist_user", flatBody, "email"))

	assert.Equal(t, "admin@test.com", resolveTarget(ctx, "系统", flatBody, "email"))
	assert.Equal(t, "admin@test.com", resolveTarget(ctx, "system", flatBody, "email"))
	assert.Equal(t, "admin@test.com", resolveTarget(ctx, "0", flatBody, "email"))
	assert.Equal(t, "admin_user", resolveTarget(ctx, "系统", flatBody, "lark"))
}

func TestPushChannelAPI(t *testing.T) {
	t.Run("validate push channel model constraints", func(t *testing.T) {
		require.Error(t, (&model.PushChannel{Name: "invalid-name!", URL: "https://hook.com", Other: "{}"}).Validate())
		require.Error(t, (&model.PushChannel{Name: "custom_channel", URL: "http://insecure-hook.com", Other: "{}"}).Validate())
		require.Error(t, (&model.PushChannel{Name: "custom_channel", URL: "https://hook.com", Other: "{invalid-json}"}).Validate())
		require.NoError(t, (&model.PushChannel{Name: "custom_channel", URL: "https://hook.com", Other: `{"content":"$content"}`}).Validate())

		require.Error(t, (&model.PushChannel{Name: "lark_channel", Type: "lark", URL: "http://open.feishu.cn"}).Validate())
		require.NoError(t, (&model.PushChannel{Name: "lark_channel", Type: "lark", URL: "https://open.feishu.cn"}).Validate())

		require.Error(t, (&model.PushChannel{Name: "tg_channel", Type: "telegram", URL: "https://api.telegram.org"}).Validate())
		require.Error(t, (&model.PushChannel{Name: "tg_channel", Type: "telegram", URL: "http://api.telegram.org", Token: "123:abc"}).Validate())
		cTelegramOk := &model.PushChannel{Name: "tg_channel", Type: "telegram", Token: "123:abc", Other: "-100123"}
		require.NoError(t, cTelegramOk.Validate())
		assert.Equal(t, "https://api.telegram.org", cTelegramOk.URL)

		assert.NoError(t, (&model.PushChannel{Name: "email_channel", Type: "email"}).Validate())
		assert.NoError(t, (&model.PushChannel{Name: "email_channel", Type: "email", URL: "smtp.exmail.qq.com:465", Token: "user@example.com", Other: "authcode"}).Validate())
	})

	dbConn, _, cleanup := setupPushTest(t)
	defer cleanup()

	r := setupTestRouter(nil)
	var createdID uint64

	t.Run("channel definitions available without init side effect", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/api/v1/admin/push/channels/definitions", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data []Definition `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Len(t, resp.Data, 4)
	})

	t.Run("admin create channel", func(t *testing.T) {
		reqBody := CreateChannelRequest{
			Name:        "my_custom_channel",
			Description: "My custom channel webhook",
			Type:        "custom",
			Token:       "my_chan_token",
			URL:         "https://webhook.site/test",
			Other:       `{"title": "$title", "body": "$content"}`,
			Enabled:     true,
		}
		bodyBytes, _ := json.Marshal(reqBody)
		req, _ := http.NewRequest("POST", "/api/v1/admin/push/channels", bytes.NewBuffer(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data model.PushChannel `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "my_custom_channel", resp.Data.Name)
		createdID = resp.Data.ID
	})

	t.Run("admin list channels", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/api/v1/admin/push/channels", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data []model.PushChannel `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Len(t, resp.Data, 1)
	})

	t.Run("admin update channel", func(t *testing.T) {
		updateReq := UpdateChannelRequest{
			Description: "Updated remark",
			Type:        "custom",
			Token:       "new_chan_token",
			URL:         "https://webhook.site/updated",
			Other:       `{"text": "$content"}`,
			Enabled:     true,
		}
		bodyBytes, _ := json.Marshal(updateReq)
		req, _ := http.NewRequest("PUT", "/api/v1/admin/push/channels/"+strconv.FormatUint(createdID, 10), bytes.NewBuffer(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var updated model.PushChannel
		require.NoError(t, dbConn.First(&updated, createdID).Error)
		assert.Equal(t, "Updated remark", updated.Description)
		assert.Equal(t, "new_chan_token", updated.Token)
		assert.JSONEq(t, `{"text": "$content"}`, updated.Other)
	})

	t.Run("admin test channel endpoint", func(t *testing.T) {
		testReq := TestChannelRequest{
			Name:   "my_custom_channel",
			Target: "test_target",
		}
		bodyBytes, _ := json.Marshal(testReq)
		req, _ := http.NewRequest("POST", "/api/v1/admin/push/channels/test", bytes.NewBuffer(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("admin delete channel and 404 boundaries", func(t *testing.T) {
		req, _ := http.NewRequest("DELETE", "/api/v1/admin/push/channels/"+strconv.FormatUint(createdID, 10), nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)

		// Deleting again returns 404.
		reqAgain, _ := http.NewRequest("DELETE", "/api/v1/admin/push/channels/"+strconv.FormatUint(createdID, 10), nil)
		wAgain := httptest.NewRecorder()
		r.ServeHTTP(wAgain, reqAgain)
		assert.Equal(t, http.StatusNotFound, wAgain.Code)

		// Invalid ID returns 400.
		reqBad, _ := http.NewRequest("DELETE", "/api/v1/admin/push/channels/0", nil)
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, reqBad)
		assert.Equal(t, http.StatusBadRequest, wBad.Code)
	})
}
