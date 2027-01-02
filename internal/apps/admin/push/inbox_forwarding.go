// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"slices"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push/internal/store"
	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	inboxForwardingDescription = "Priority-based inbox forwarding policy (JSON)"

	errLoadInboxForwardingFailed   = "failed to load inbox forwarding policy"
	errSaveInboxForwardingFailed   = "failed to save inbox forwarding policy"
	errForwardingRequiresChannel   = "at least one enabled notification channel is required when forwarding is enabled"
	errForwardingDuplicateChannel  = "duplicate notification channel in forwarding rules"
	errForwardingInvalidPriority   = "invalid forwarding priority threshold"
	errForwardingChannelNotFound   = "referenced notification channel does not exist"
	errForwardingChannelDisabled   = "referenced notification channel is disabled"
	errForwardingTargetRequired    = "recipient target is required for the selected channel"
	errForwardingInvalidEmail      = "invalid recipient email address"
)

type storedInboxForwardingPolicy struct {
	Enabled bool                         `json:"enabled"`
	Routes  []storedInboxForwardingRoute `json:"routes"`
}

type storedInboxForwardingRoute struct {
	ChannelID   uint64   `json:"channel_id"`
	ChannelName string   `json:"channel_name,omitempty"`
	ChannelType string   `json:"channel_type,omitempty"`
	MinPriority string   `json:"min_priority"`
	Targets     []string `json:"targets"`
}

// InboxForwardingChannelView exposes non-sensitive channel metadata for forwarding configuration.
type InboxForwardingChannelView struct {
	ID               uint64 `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Type             string `json:"type"`
	Enabled          bool   `json:"enabled"`
	TargetRequired   bool   `json:"target_required"`
	HasDefaultTarget bool   `json:"has_default_target"`
}

// InboxForwardingRouteView represents one channel forwarding rule hydrated with channel availability.
type InboxForwardingRouteView struct {
	ChannelID          uint64   `json:"channel_id"`
	ChannelName        string   `json:"channel_name"`
	ChannelType        string   `json:"channel_type"`
	ChannelDescription string   `json:"channel_description"`
	ChannelEnabled     bool     `json:"channel_enabled"`
	ChannelMissing     bool     `json:"channel_missing"`
	TargetRequired     bool     `json:"target_required"`
	HasDefaultTarget   bool     `json:"has_default_target"`
	MinPriority        string   `json:"min_priority"`
	Targets            []string `json:"targets"`
}

// InboxForwardingPolicyView is returned to the admin console without leaking channel credentials.
type InboxForwardingPolicyView struct {
	Enabled  bool                         `json:"enabled"`
	Routes   []InboxForwardingRouteView   `json:"routes"`
	Channels []InboxForwardingChannelView `json:"channels"`
}

// UpdateInboxForwardingRouteRequest carries a single channel forwarding rule update.
type UpdateInboxForwardingRouteRequest struct {
	ChannelID   uint64   `json:"channel_id" binding:"required"`
	MinPriority string   `json:"min_priority" binding:"required"`
	Targets     []string `json:"targets"`
}

// UpdateInboxForwardingRequest updates the global inbox forwarding toggle and per-channel rules.
type UpdateInboxForwardingRequest struct {
	Enabled bool                                `json:"enabled"`
	Routes  []UpdateInboxForwardingRouteRequest `json:"routes"`
}

// GetInboxForwarding 获取站内信转发规则
// @Summary 获取站内信转发规则
// @Description 返回站内信分级转发总开关、各渠道规则和可用状态，不包含任何渠道凭据
// @Tags admin-push
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=push.InboxForwardingPolicyView} "站内信转发规则"
// @Failure 401 {object} response.Any "未登录"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/inbox-forwarding [get]
func GetInboxForwarding(c *gin.Context) {
	view, err := getInboxForwarding(c.Request.Context())
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UpdateInboxForwarding 保存站内信转发规则
// @Summary 保存站内信转发规则
// @Description 保存站内信分级转发总开关与各渠道最低转发优先级规则，仅对保存后的新消息生效
// @Tags admin-push
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body push.UpdateInboxForwardingRequest true "转发规则参数"
// @Success 200 {object} response.Any{data=push.InboxForwardingPolicyView} "保存后的站内信转发规则"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/push/inbox-forwarding [put]
func UpdateInboxForwarding(c *gin.Context) {
	var req UpdateInboxForwardingRequest
	if !httpx.BindJSON(c, &req) {
		return
	}
	view, err := updateInboxForwarding(c.Request.Context(), req)
	if err != nil {
		abortPushError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

func channelTargetRequirements(ch *model.PushChannel) (targetRequired bool, hasDefaultTarget bool) {
	switch ch.Type {
	case channelEmail:
		return true, false
	case channelTelegram:
		hasDefault := strings.TrimSpace(ch.Other) != ""
		return !hasDefault, hasDefault
	default:
		return false, true
	}
}

func loadStoredInboxForwardingPolicy(ctx context.Context) (storedInboxForwardingPolicy, error) {
	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyPushInboxForwardingPolicy)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return storedInboxForwardingPolicy{Enabled: false, Routes: []storedInboxForwardingRoute{}}, nil
		}
		return storedInboxForwardingPolicy{}, err
	}
	raw := strings.TrimSpace(sc.Value)
	if raw == "" {
		return storedInboxForwardingPolicy{Enabled: false, Routes: []storedInboxForwardingRoute{}}, nil
	}
	var policy storedInboxForwardingPolicy
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return storedInboxForwardingPolicy{}, err
	}
	if policy.Routes == nil {
		policy.Routes = []storedInboxForwardingRoute{}
	}
	return policy, nil
}

func hydrateInboxForwardingView(policy storedInboxForwardingPolicy, channels []model.PushChannel) InboxForwardingPolicyView {
	channelByID := make(map[uint64]model.PushChannel, len(channels))
	channelViews := make([]InboxForwardingChannelView, 0, len(channels))
	for i := range channels {
		ch := &channels[i]
		channelByID[ch.ID] = *ch
		targetReq, hasDefault := channelTargetRequirements(ch)
		channelViews = append(channelViews, InboxForwardingChannelView{
			ID:               ch.ID,
			Name:             ch.Name,
			Description:      ch.Description,
			Type:             ch.Type,
			Enabled:          ch.Enabled,
			TargetRequired:   targetReq,
			HasDefaultTarget: hasDefault,
		})
	}

	routeViews := make([]InboxForwardingRouteView, 0, len(policy.Routes))
	for _, r := range policy.Routes {
		targets := r.Targets
		if targets == nil {
			targets = []string{}
		}
		ch, exists := channelByID[r.ChannelID]
		if !exists {
			routeViews = append(routeViews, InboxForwardingRouteView{
				ChannelID:      r.ChannelID,
				ChannelName:    r.ChannelName,
				ChannelType:    r.ChannelType,
				ChannelEnabled: false,
				ChannelMissing: true,
				TargetRequired: r.ChannelType == channelEmail,
				MinPriority:    r.MinPriority,
				Targets:        targets,
			})
			continue
		}
		targetReq, hasDefault := channelTargetRequirements(&ch)
		routeViews = append(routeViews, InboxForwardingRouteView{
			ChannelID:          ch.ID,
			ChannelName:        ch.Name,
			ChannelType:        ch.Type,
			ChannelDescription: ch.Description,
			ChannelEnabled:     ch.Enabled,
			ChannelMissing:     false,
			TargetRequired:     targetReq,
			HasDefaultTarget:   hasDefault,
			MinPriority:        r.MinPriority,
			Targets:            targets,
		})
	}

	return InboxForwardingPolicyView{
		Enabled:  policy.Enabled,
		Routes:   routeViews,
		Channels: channelViews,
	}
}

func getInboxForwarding(ctx context.Context) (InboxForwardingPolicyView, error) {
	policy, err := loadStoredInboxForwardingPolicy(ctx)
	if err != nil {
		return InboxForwardingPolicyView{}, newInternalError(errLoadInboxForwardingFailed, err)
	}
	channels, err := store.ListPushChannels(ctx)
	if err != nil {
		return InboxForwardingPolicyView{}, newInternalError(errListChannelsFailed, err)
	}
	return hydrateInboxForwardingView(policy, channels), nil
}

func normalizeTargets(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || slices.Contains(out, trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func validateEmailTargets(targets []string) error {
	for _, addr := range targets {
		if strings.ContainsAny(addr, "\r\n") {
			return newBadRequestError(errForwardingInvalidEmail)
		}
		parsed, err := mail.ParseAddress(addr)
		if err != nil || parsed.Address == "" || parsed.Address != addr {
			return newBadRequestError(errForwardingInvalidEmail)
		}
	}
	return nil
}

func loadExistingForwardingRoutes(ctx context.Context) map[uint64]storedInboxForwardingRoute {
	existingPolicy, err := loadStoredInboxForwardingPolicy(ctx)
	if err != nil {
		logger.WarnF(ctx, "push_inbox_forwarding: failed to load existing policy before update: %v", err)
		return map[uint64]storedInboxForwardingRoute{}
	}
	routes := make(map[uint64]storedInboxForwardingRoute, len(existingPolicy.Routes))
	for _, r := range existingPolicy.Routes {
		routes[r.ChannelID] = r
	}
	return routes
}

func updateInboxForwarding(ctx context.Context, req UpdateInboxForwardingRequest) (InboxForwardingPolicyView, error) {
	existingRouteByID := loadExistingForwardingRoutes(ctx)

	channels, err := store.ListPushChannels(ctx)
	if err != nil {
		return InboxForwardingPolicyView{}, newInternalError(errListChannelsFailed, err)
	}
	channelByID := make(map[uint64]model.PushChannel, len(channels))
	for i := range channels {
		channelByID[channels[i].ID] = channels[i]
	}

	if req.Enabled && len(req.Routes) == 0 {
		return InboxForwardingPolicyView{}, newBadRequestError(errForwardingRequiresChannel)
	}

	seen := make(map[uint64]struct{}, len(req.Routes))
	storedRoutes := make([]storedInboxForwardingRoute, 0, len(req.Routes))
	for _, route := range req.Routes {
		if _, dup := seen[route.ChannelID]; dup {
			return InboxForwardingPolicyView{}, newBadRequestError(errForwardingDuplicateChannel)
		}
		seen[route.ChannelID] = struct{}{}

		stored, buildErr := validateAndBuildForwardingRoute(req.Enabled, route, channelByID, existingRouteByID)
		if buildErr != nil {
			return InboxForwardingPolicyView{}, buildErr
		}
		storedRoutes = append(storedRoutes, stored)
	}

	policy := storedInboxForwardingPolicy{
		Enabled: req.Enabled,
		Routes:  storedRoutes,
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return InboxForwardingPolicyView{}, newInternalError(errSaveInboxForwardingFailed, err)
	}
	if err := settings.SaveOrUpdateSystemConfigWithDescription(
		ctx,
		model.ConfigKeyPushInboxForwardingPolicy,
		string(raw),
		inboxForwardingDescription,
	); err != nil {
		return InboxForwardingPolicyView{}, newInternalError(errSaveInboxForwardingFailed, err)
	}
	return hydrateInboxForwardingView(policy, channels), nil
}

func validateAndBuildForwardingRoute(
	enabled bool,
	route UpdateInboxForwardingRouteRequest,
	channelByID map[uint64]model.PushChannel,
	existingRouteByID map[uint64]storedInboxForwardingRoute,
) (storedInboxForwardingRoute, error) {
	priority, ok := cpinbox.ParsePriority(route.MinPriority)
	if !ok {
		return storedInboxForwardingRoute{}, newBadRequestError(errForwardingInvalidPriority)
	}
	targets := normalizeTargets(route.Targets)

	ch, exists := channelByID[route.ChannelID]
	if !exists {
		if enabled {
			return storedInboxForwardingRoute{}, newBadRequestError(errForwardingChannelNotFound)
		}
		prev := existingRouteByID[route.ChannelID]
		return storedInboxForwardingRoute{
			ChannelID:   route.ChannelID,
			ChannelName: prev.ChannelName,
			ChannelType: prev.ChannelType,
			MinPriority: string(priority),
			Targets:     targets,
		}, nil
	}

	if ch.Type == channelEmail && len(targets) > 0 {
		if vErr := validateEmailTargets(targets); vErr != nil {
			return storedInboxForwardingRoute{}, vErr
		}
	}

	if enabled {
		if !ch.Enabled {
			return storedInboxForwardingRoute{}, newBadRequestError(errForwardingChannelDisabled)
		}
		targetReq, _ := channelTargetRequirements(&ch)
		if targetReq && len(targets) == 0 {
			return storedInboxForwardingRoute{}, newBadRequestError(errForwardingTargetRequired)
		}
	}

	return storedInboxForwardingRoute{
		ChannelID:   ch.ID,
		ChannelName: ch.Name,
		ChannelType: ch.Type,
		MinPriority: string(priority),
		Targets:     targets,
	}, nil
}

// HandleInboxMessageCreated evaluates inbox forwarding rules for a newly persisted inbox message.
func HandleInboxMessageCreated(ctx context.Context, event listener.InboxMessageCreated) {
	DefaultTrigger.TriggerInboxForwarding(ctx, event)
}

// TriggerInboxForwarding asynchronously evaluates forwarding rules and enqueues push:send tasks.
//
//nolint:contextcheck
func (t *EventTrigger) TriggerInboxForwarding(ctx context.Context, event listener.InboxMessageCreated) {
	asyncCtx := context.WithoutCancel(ctx)
	t.wg.Add(1)
	util.Go(func() {
		defer t.wg.Done()
		t.dispatchInboxForwarding(asyncCtx, event)
	})
}

func (t *EventTrigger) dispatchInboxForwarding(ctx context.Context, event listener.InboxMessageCreated) {
	policy, err := loadStoredInboxForwardingPolicy(ctx)
	if err != nil {
		logger.ErrorF(ctx, "push_inbox_forwarding: failed to load policy: %v", err)
		return
	}
	if !policy.Enabled || len(policy.Routes) == 0 {
		return
	}

	msgPriority, ok := cpinbox.ParsePriority(event.Priority)
	if !ok {
		logger.WarnF(ctx, "push_inbox_forwarding: skipping message %d with invalid priority %q", event.MessageID, event.Priority)
		return
	}

	eventKey := "inbox:" + event.Source
	customURL := resolveInboxForwardingURL(ctx, event.Link)
	msg := NotificationMessage{
		Title:   fmt.Sprintf("[%s] %s", msgPriority, event.Title),
		Content: event.Content,
		Level:   inboxPriorityToPushLevel(msgPriority),
		Ext: map[string]any{
			"source":     event.Source,
			"priority":   string(msgPriority),
			"message_id": event.MessageID,
			"url":        customURL,
		},
	}

	for _, route := range policy.Routes {
		minPriority, minOK := cpinbox.ParsePriority(route.MinPriority)
		if !minOK || !cpinbox.PriorityMatchesMin(msgPriority, minPriority) {
			continue
		}
		channel, err := store.GetPushChannelByID(ctx, route.ChannelID)
		if err != nil || !channel.Enabled {
			logger.WarnF(ctx, "push_inbox_forwarding: skipping unavailable channel id=%d (err=%v)", route.ChannelID, err)
			continue
		}
		targets := normalizeTargets(route.Targets)
		targetReq, _ := channelTargetRequirements(&channel)
		if len(targets) == 0 {
			if targetReq {
				logger.WarnF(ctx, "push_inbox_forwarding: skipping channel %s (id=%d) without required target", channel.Name, channel.ID)
				continue
			}
			targets = []string{""}
		}
		for _, target := range targets {
			payload := buildChannelSendPayload(ctx, eventKey, &channel, target, msg, event.Source, customURL)
			if err := enqueuePushTask(ctx, payload); err != nil {
				logger.ErrorF(ctx, "push_inbox_forwarding: failed to enqueue push task for channel %s -> %s: %v", channel.Name, target, err)
			}
		}
	}
}

func inboxPriorityToPushLevel(priority cpinbox.Priority) string {
	switch priority {
	case cpinbox.P0, cpinbox.P1:
		return "CRITICAL"
	case cpinbox.P2:
		return "IMPORTANT"
	default:
		return defaultLevelInfo
	}
}

func resolveInboxForwardingURL(ctx context.Context, link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	serverAddr := strings.TrimRight(strings.TrimSpace(readOptionalSystemConfig(ctx, model.ConfigKeyServerAddress)), "/")
	if serverAddr != "" && strings.HasPrefix(link, "/") {
		return serverAddr + link
	}
	return link
}
