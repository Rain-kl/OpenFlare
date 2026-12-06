// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgpush "github.com/Rain-kl/OpenFlare/pkg/push"
	"gorm.io/gorm"
)

const (
	defaultPage     = 1
	defaultPageSize = 20
	maxPageSize     = 100
	defaultSMTPPort = "587"
)

type smtpConfig struct {
	Host     string
	Port     string
	Username string
	Password string
}

// CreateEventRequest 创建事件请求参数
type CreateEventRequest struct {
	EventKey string   `json:"event_key"`
	TaskType string   `json:"task_type"` // 关联的异步任务类型
	Channels []string `json:"channels"`
	Targets  []string `json:"targets"`
	Template string   `json:"template"`
	Enabled  bool     `json:"enabled"`
}

// UpdateEventRequest 更新事件请求参数
type UpdateEventRequest struct {
	Channels []string `json:"channels"`
	Targets  []string `json:"targets"`
	Template string   `json:"template" binding:"required"`
	Enabled  bool     `json:"enabled"`
}

// TestPushRequest 测试推送通道请求参数
type TestPushRequest struct {
	Config pkgpush.Config `json:"config" binding:"required"`
	Target string         `json:"target"`
}

// pushHistoriesResponse 推送历史分页响应
type pushHistoriesResponse struct {
	Total   int64               `json:"total"`
	Results []model.PushHistory `json:"results"`
}

// CreateChannelRequest 创建通道参数
type CreateChannelRequest struct {
	Name        string `json:"name" binding:"required"`
	Description string `json:"description"`
	Type        string `json:"type" binding:"required"`
	Token       string `json:"token"`
	URL         string `json:"url"`
	Other       string `json:"other"`
	Enabled     bool   `json:"enabled"`
}

// UpdateChannelRequest 修改通道参数
type UpdateChannelRequest struct {
	Description string `json:"description"`
	Type        string `json:"type" binding:"required"`
	Token       string `json:"token"`
	URL         string `json:"url"`
	Other       string `json:"other"`
	Enabled     bool   `json:"enabled"`
}

// TestChannelRequest 测试通道连通性参数
type TestChannelRequest struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Token  string `json:"token"`
	URL    string `json:"url"`
	Other  string `json:"other"`
	Target string `json:"target"`
}

// CustomPushRequest 外部公开推送请求参数
type CustomPushRequest struct {
	Title       string `json:"title" form:"title"`
	Description string `json:"description" form:"description"`
	Content     string `json:"content" form:"content"`
	URL         string `json:"url" form:"url"`
	To          string `json:"to" form:"to"`
	Token       string `json:"token" form:"token"`
}

// This persisted recipient alias predates localization. Display translations
// must never expand the set of reserved routing identifiers.
const legacySystemTarget = "\u7cfb\u7edf"

// SyncEvents automatically registers/updates built-in events in the database.
func SyncEvents(ctx context.Context) error {
	return syncBuiltInEvents(ctx)
}

func readOptionalSystemConfig(ctx context.Context, key string) string {
	sc, err := settings.GetSystemConfigByKey(ctx, key)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[Push] failed to read system config %s: %v", key, err)
		}
		return ""
	}
	return sc.Value
}

func loadSMTPConfig(ctx context.Context) smtpConfig {
	return smtpConfig{
		Host:     readOptionalSystemConfig(ctx, model.ConfigKeySMTPHost),
		Port:     readOptionalSystemConfig(ctx, model.ConfigKeySMTPPort),
		Username: readOptionalSystemConfig(ctx, model.ConfigKeySMTPUsername),
		Password: readOptionalSystemConfig(ctx, model.ConfigKeySMTPPassword),
	}
}

func resolveSMTPFields(ctx context.Context, url, token, other string) (string, string, string) {
	if url != "" && token != "" {
		return url, token, other
	}
	smtp := loadSMTPConfig(ctx)
	if smtp.Host == "" || smtp.Username == "" {
		return url, token, other
	}
	port := smtp.Port
	if port == "" {
		port = defaultSMTPPort
	}
	if url == "" {
		url = smtp.Host + ":" + port
	}
	if token == "" {
		token = smtp.Username
	}
	if other == "" {
		other = smtp.Password
	}
	return url, token, other
}

func applySMTPFallbackToPushConfig(ctx context.Context, cfg *pkgpush.Config) {
	if cfg.Channel != channelEmail || (cfg.URL != "" && cfg.Key != "") {
		return
	}
	url, key, secret := resolveSMTPFields(ctx, cfg.URL, cfg.Key, cfg.Secret)
	cfg.URL = url
	cfg.Key = key
	cfg.Secret = secret
}

func syncBuiltInEvents(ctx context.Context) error {
	for _, meta := range snapshotBuiltInEvents() {
		_, err := store.GetPushEventByKey(ctx, meta.Key)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var defaultTemplateStr string
			if defaultTemplateBytes, err := json.Marshal(meta.DefaultTemplate); err == nil {
				defaultTemplateStr = string(defaultTemplateBytes)
			}
			event := model.PushEvent{
				EventKey: meta.Key,
				Name:     meta.Name,
				Channels: []string{},
				Targets:  []string{},
				Template: defaultTemplateStr,
				Enabled:  false,
			}
			if err := store.CreatePushEvent(ctx, &event); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

func listLocalizedPushEvents(ctx context.Context, locale string) ([]model.PushEvent, error) {
	events, err := store.ListPushEvents(ctx)
	if err != nil {
		return nil, newInternalError(errListEventsFailed, err)
	}
	for index := range events {
		events[index] = localizePushEvent(locale, events[index])
	}
	return events, nil
}

func listLocalizedBuiltInEvents(locale string) []EventMetadata {
	metas := snapshotBuiltInEvents()
	for index := range metas {
		metas[index] = localizeEventMetadata(locale, metas[index])
	}
	return metas
}

func createPushEvent(ctx context.Context, req CreateEventRequest) (model.PushEvent, error) {
	eventKey, eventName, defaultTemplateBytes, err := getEventInfo(req)
	if err != nil {
		return model.PushEvent{}, err
	}

	count, err := store.CountPushEventsByKey(ctx, eventKey)
	if err != nil {
		return model.PushEvent{}, newInternalError(errCreateEventFailed, err)
	}
	if count > 0 {
		return model.PushEvent{}, newBadRequestError(errDuplicateEvent)
	}

	templateStr := strings.TrimSpace(req.Template)
	if templateStr == "" {
		templateStr = string(defaultTemplateBytes)
	} else {
		var tempMap map[string]any
		if err := json.Unmarshal([]byte(templateStr), &tempMap); err != nil {
			return model.PushEvent{}, newBadRequestError(errInvalidEventTemplate)
		}
	}

	channels := req.Channels
	if channels == nil {
		channels = []string{}
	}
	targets := req.Targets
	if targets == nil {
		targets = []string{}
	}

	event := model.PushEvent{
		EventKey: eventKey,
		Name:     eventName,
		TaskType: req.TaskType,
		Channels: channels,
		Targets:  targets,
		Template: templateStr,
		Enabled:  req.Enabled,
	}
	if err := event.Validate(); err != nil {
		return model.PushEvent{}, newBadRequestError(err.Error())
	}
	if err := store.CreatePushEvent(ctx, &event); err != nil {
		return model.PushEvent{}, newInternalError(errCreateEventFailed, err)
	}
	return event, nil
}

func deletePushEvent(ctx context.Context, id uint64) error {
	event, err := store.GetPushEventByID(ctx, id)
	if err != nil {
		return mapNotFoundOrInternal(err, errEventNotFound, errDeleteEventFailed)
	}
	if err := store.DeletePushEvent(ctx, &event); err != nil {
		return newInternalError(errDeleteEventFailed, err)
	}
	return nil
}

func updatePushEvent(ctx context.Context, id uint64, req UpdateEventRequest) error {
	event, err := store.GetPushEventByID(ctx, id)
	if err != nil {
		return mapNotFoundOrInternal(err, errEventNotFound, errLoadPushEventFailed)
	}

	event.Channels = req.Channels
	event.Targets = req.Targets
	event.Template = req.Template
	event.Enabled = req.Enabled
	if err := event.Validate(); err != nil {
		return newBadRequestError(err.Error())
	}
	if err := store.SavePushEvent(ctx, &event); err != nil {
		return newInternalError(errUpdateEventFailed, err)
	}
	return nil
}

func togglePushEvent(ctx context.Context, id uint64) (bool, error) {
	event, err := store.GetPushEventByID(ctx, id)
	if err != nil {
		return false, mapNotFoundOrInternal(err, errEventNotFound, errLoadPushEventFailed)
	}

	enabled := !event.Enabled
	if enabled && len(event.Channels) == 0 {
		return false, newBadRequestError(errEnableWithoutChannels)
	}
	if err := store.UpdatePushEventEnabled(ctx, &event, enabled); err != nil {
		return false, newInternalError(errToggleEventFailed, err)
	}
	return enabled, nil
}

func listPushHistories(ctx context.Context, eventKey, status, pageRaw, pageSizeRaw string) (pushHistoriesResponse, error) {
	page, _ := strconv.Atoi(pageRaw)
	if page < 1 {
		page = defaultPage
	}
	pageSize, _ := strconv.Atoi(pageSizeRaw)
	if pageSize < 1 {
		pageSize = defaultPageSize
	}
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}

	total, results, err := store.ListPushHistories(ctx, store.PushHistoryListFilter{
		EventKey: eventKey,
		Status:   status,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		return pushHistoriesResponse{}, newInternalError(errListHistoriesFailed, err)
	}
	return pushHistoriesResponse{
		Total:   total,
		Results: results,
	}, nil
}

func testPush(ctx context.Context, req TestPushRequest) error {
	pusher, err := pkgpush.GetPusher(req.Config.Channel)
	if err != nil {
		return newBadRequestError(err.Error())
	}
	if err := pusher.ValidateConfig(req.Config); err != nil {
		return newBadRequestError(fmt.Sprintf("validation failed: %v", err))
	}

	applySMTPFallbackToPushConfig(ctx, &req.Config)

	testBody := map[string]any{
		keyTitle:   "Notification channel test",
		keyContent: "Receiving this message confirms that the notification channel connectivity test succeeded.",
		keyLevel:   defaultLevelInfo,
	}
	if _, err := pusher.Send(ctx, req.Config, req.Target, testBody, "", nil); err != nil {
		return newBadRequestError(err.Error())
	}
	return nil
}

func listPushChannels(ctx context.Context) ([]model.PushChannel, error) {
	channels, err := store.ListPushChannels(ctx)
	if err != nil {
		return nil, newInternalError(errListChannelsFailed, err)
	}
	return channels, nil
}

func createPushChannel(ctx context.Context, req CreateChannelRequest) (model.PushChannel, error) {
	count, err := store.CountPushChannelsByName(ctx, req.Name)
	if err != nil {
		return model.PushChannel{}, newInternalError(errCreateChannelFailed, err)
	}
	if count > 0 {
		return model.PushChannel{}, newBadRequestError(errDuplicateChannel)
	}

	channel := model.PushChannel{
		Name:        req.Name,
		Description: req.Description,
		Type:        req.Type,
		Token:       req.Token,
		URL:         req.URL,
		Other:       req.Other,
		Enabled:     req.Enabled,
	}
	if err := channel.Validate(); err != nil {
		return model.PushChannel{}, newBadRequestError(err.Error())
	}
	if err := store.CreatePushChannel(ctx, &channel); err != nil {
		return model.PushChannel{}, newInternalError(errCreateChannelFailed, err)
	}
	return channel, nil
}

func updatePushChannel(ctx context.Context, id uint64, req UpdateChannelRequest) (model.PushChannel, error) {
	channel, err := store.GetPushChannelByID(ctx, id)
	if err != nil {
		return model.PushChannel{}, mapNotFoundOrInternal(err, errChannelNotFound, errUpdateChannelFailed)
	}

	channel.Description = req.Description
	channel.Type = req.Type
	channel.Token = req.Token
	channel.URL = req.URL
	channel.Other = req.Other
	channel.Enabled = req.Enabled
	if err := channel.Validate(); err != nil {
		return model.PushChannel{}, newBadRequestError(err.Error())
	}
	if err := store.SavePushChannel(ctx, &channel); err != nil {
		return model.PushChannel{}, newInternalError(errUpdateChannelFailed, err)
	}
	return channel, nil
}

func deletePushChannel(ctx context.Context, id uint64) error {
	channel, err := store.GetPushChannelByID(ctx, id)
	if err != nil {
		return mapNotFoundOrInternal(err, errChannelNotFound, errDeleteChannelFailed)
	}
	if err := store.DeletePushChannel(ctx, &channel); err != nil {
		return newInternalError(errDeleteChannelFailed, err)
	}
	return nil
}

func loadChannelForTest(ctx context.Context, req TestChannelRequest) (model.PushChannel, error) {
	var channel model.PushChannel
	if req.Name != "" {
		loaded, err := store.GetPushChannelByName(ctx, req.Name)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.PushChannel{}, newBadRequestError(errChannelNotFound)
			}
			return model.PushChannel{}, newInternalError(errListChannelsFailed, err)
		}
		channel = *loaded
	} else {
		channel = model.PushChannel{
			Name:    "test_temp",
			URL:     req.URL,
			Token:   req.Token,
			Other:   req.Other,
			Type:    req.Type,
			Enabled: true,
		}
	}

	if channel.Type == channelEmail {
		channel.URL, channel.Token, channel.Other = resolveSMTPFields(ctx, channel.URL, channel.Token, channel.Other)
	}
	if err := channel.Validate(); err != nil {
		return model.PushChannel{}, newBadRequestError(err.Error())
	}
	return channel, nil
}

func testPushChannel(ctx context.Context, req TestChannelRequest) error {
	channel, err := loadChannelForTest(ctx, req)
	if err != nil {
		return err
	}

	msg := NotificationMessage{
		Title:   "Channel test notification",
		Content: "This is a system notification channel connectivity test.",
		Level:   defaultLevelInfo,
	}
	payload := buildChannelSendPayload(ctx, "test_channel", &channel, req.Target, msg, "System channel test", "https://example.com")
	if err := enqueuePushTask(ctx, payload); err != nil {
		return newInternalError(errEnqueuePushFailed, err)
	}
	return nil
}

func buildChannelSendPayload(ctx context.Context, eventKey string, channel *model.PushChannel, target string, msg NotificationMessage, description, customURL string) SendPayload {
	var cfg pkgpush.Config
	var renderedTemplate string

	switch channel.Type {
	case channelLark:
		cfg = pkgpush.Config{Channel: channelLark, URL: channel.URL, Secret: channel.Token}
		renderedTemplate = channel.Other
	case channelEmail:
		url, token, other := resolveSMTPFields(ctx, channel.URL, channel.Token, channel.Other)
		cfg = pkgpush.Config{Channel: channelEmail, URL: url, Key: token, Secret: other}
	case channelTelegram:
		cfg = pkgpush.Config{Channel: channelTelegram, URL: channel.URL, Secret: channel.Token, Key: channel.Other}
	default:
		cfg = pkgpush.Config{Channel: channelCustom, URL: channel.URL}
		renderedTemplate = renderCustomPayload(channel.Other, CustomPushRequest{
			Title:       msg.Title,
			Content:     msg.Content,
			Description: description,
			URL:         customURL,
			To:          target,
		})
	}

	return SendPayload{
		EventKey: eventKey,
		Config:   cfg,
		Target:   target,
		Body:     msg,
		Template: renderedTemplate,
	}
}

func escapeJSONString(s string) string {
	b, err := json.Marshal(s)
	const minJSONLen = 2
	if err == nil && len(b) >= minJSONLen {
		return string(b[1 : len(b)-1])
	}
	return s
}

func renderCustomPayload(template string, req CustomPushRequest) string {
	replacer := strings.NewReplacer(
		"$title", escapeJSONString(req.Title),
		"$description", escapeJSONString(req.Description),
		"$content", escapeJSONString(req.Content),
		"$url", escapeJSONString(req.URL),
		"$to", escapeJSONString(req.To),
	)
	return replacer.Replace(template)
}

func listActivePushEventsByTaskType(ctx context.Context, taskType string) ([]model.PushEvent, error) {
	return store.ListActivePushEventsByTaskType(ctx, taskType)
}

func loadUserFromPayload(ctx context.Context, data map[string]any) any {
	if u, exists := data["user"]; exists && u != nil {
		return u
	}

	if userID, ok := extractUserID(data); ok && userID > 0 {
		if user, err := identity.GetUserByID(ctx, userID); err == nil {
			return &user
		}
	}

	if username := extractUsername(data); username != "" {
		if user, err := identity.GetUserByUsername(ctx, username); err == nil {
			return &user
		}
	}
	return nil
}

func recordPushHistory(ctx context.Context, req SendPayload, status, errMsg string) error {
	title := req.Body.Title
	content := req.Body.Content
	level := req.Body.Level
	if title == "" {
		title = "System notification"
	}
	if level == "" {
		level = defaultLevelInfo
	}

	target := req.Target
	if target == "" {
		if req.Config.URL != "" {
			target = req.Config.URL
			const maxTargetLen = 50
			const truncatedLen = 47
			if len(target) > maxTargetLen {
				target = target[:truncatedLen] + "..."
			}
		} else {
			target = "default"
		}
	}

	history := model.PushHistory{
		EventKey: req.EventKey,
		Channel:  req.Config.Channel,
		Target:   target,
		Title:    title,
		Content:  content,
		Level:    level,
		Status:   status,
		ErrorMsg: errMsg,
	}
	return store.CreatePushHistory(ctx, &history)
}

func resolveTargetUser(ctx context.Context, resolved, _ string) (identity.User, bool) {
	found := false
	var user identity.User

	if id, err := strconv.ParseUint(resolved, 10, 64); err == nil {
		if u, err := identity.GetUserByID(ctx, id); err == nil {
			user = u
			found = true
		}
	}
	if !found {
		if u, err := identity.GetUserByUsername(ctx, resolved); err == nil {
			user = u
			found = true
		}
	}
	return user, found
}

func resolveSystemTarget(ctx context.Context, resolved, channel string) (string, bool) {
	if resolved != legacySystemTarget && resolved != "system" && resolved != "0" {
		return "", false
	}
	adminUser, err := identity.GetFirstAdminUser(ctx)
	if err != nil {
		return resolved, true
	}
	if channel == channelEmail && adminUser.Email != "" {
		return adminUser.Email, true
	}
	if channel != channelEmail && adminUser.Username != "" {
		return adminUser.Username, true
	}
	return resolved, true
}

func getSystemUser(ctx context.Context) *identity.User {
	user := identity.GetSystemUser(ctx)
	return &user
}

func getEventInfo(req CreateEventRequest) (string, string, []byte, error) {
	if req.TaskType != "" {
		meta := task.GetTaskMetaByAsynqTask(req.TaskType)
		if meta == nil {
			return "", "", nil, newBadRequestError(errUnsupportedTaskType)
		}
		eventKey := "task_completed:" + req.TaskType
		eventName := "Task completed: " + meta.Name
		defaultTemplate := NotificationMessage{
			Title:   "Task completed: " + meta.Name,
			Content: "Asynchronous task {{task_name}} (ID: {{task_id}}) completed. Status: {{task_status}}; duration: {{task_duration}} ms.",
			Level:   defaultLevelInfo,
		}
		defaultTemplateBytes, err := json.Marshal(defaultTemplate)
		if err != nil {
			return "", "", nil, newInternalError(errCreateEventFailed, err)
		}
		return eventKey, eventName, defaultTemplateBytes, nil
	}

	if req.EventKey == "" {
		return "", "", nil, newBadRequestError(errMissingEventTarget)
	}

	meta, found := findBuiltInEvent(req.EventKey)
	if !found {
		return "", "", nil, newBadRequestError(errUnsupportedEventKey)
	}

	defaultTemplateBytes, err := json.Marshal(meta.DefaultTemplate)
	if err != nil {
		return "", "", nil, newInternalError(errCreateEventFailed, err)
	}
	return req.EventKey, meta.Name, defaultTemplateBytes, nil
}

// CountPushHistoriesCreatedBefore reports the size of a pending notification history cleanup.
func CountPushHistoriesCreatedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return store.CountPushHistoriesCreatedBefore(ctx, cutoff)
}

// DeletePushHistoriesCreatedBefore removes notification history prior to the retention cutoff.
func DeletePushHistoriesCreatedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return store.DeletePushHistoriesCreatedBefore(ctx, cutoff)
}
