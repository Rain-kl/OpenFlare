// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	computeLogViewerLimit = 64
	computeLogKeepAlive   = 15 * time.Second
)

var computeLogViewers = make(chan struct{}, computeLogViewerLimit)

// RuntimeLogsHandler streams the application's guest output while the viewer is connected.
// @Summary 实时查看边缘计算应用运行日志
// @Description SSE ready 事件表示订阅已建立，logs 事件包含计算节点、版本和 stdout 或 stderr 输出。
// @Tags openflare-compute
// @Produce text/event-stream
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Success 200 {string} string "SSE 日志流"
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 429 {object} response.Any
// @Failure 500 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/compute/{id}/runtime-logs [get]
func RuntimeLogsHandler(c *gin.Context) {
	projectID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	userID, ok := oauth.CurrentUserID(c)
	if !ok {
		response.AbortUnauthorized(c, "computeOperatorRequired")
		return
	}
	ctx := c.Request.Context()
	project, err := cpcompute.GetProject(db.WithPrimaryReads(ctx), projectID)
	if err == nil && project.OwnerUserID != userID {
		err = cpcompute.ErrNotFound
	}
	if err != nil {
		Respond(c, nil, err)
		return
	}
	select {
	case computeLogViewers <- struct{}{}:
		defer func() { <-computeLogViewers }()
	default:
		response.AbortTooManyRequests(c, "computeRuntimeLogViewLimit")
		return
	}

	local, remote, unsubscribe, err := cpcompute.SubscribeRuntimeLogs(ctx, projectID)
	if err != nil {
		logger.WarnF(ctx, "subscribe to compute runtime logs: %v", err)
		response.AbortWithError(c, http.StatusServiceUnavailable, "computeRuntimeLogsUnavailable")
		return
	}
	defer unsubscribe()
	streamComputeLogs(c, local, remote)
}

func streamComputeLogs(c *gin.Context, local <-chan string, remote <-chan *redis.Message) {
	ctx := c.Request.Context()
	send, closeStream := httpx.EventStream(c)
	defer closeStream()
	if !send("ready", struct{}{}) {
		return
	}
	ticker := time.NewTicker(computeLogKeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case payload, ok := <-local:
			if !ok || !send("logs", json.RawMessage(payload)) {
				return
			}
		case message, ok := <-remote:
			if !ok || !send("logs", json.RawMessage(message.Payload)) {
				return
			}
		case <-ticker.C:
			if !send("keepalive", struct{}{}) {
				return
			}
		}
	}
}
