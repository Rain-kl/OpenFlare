// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	computeLogQueueSize        = 16
	computeLogViewerLimit      = 64
	computeLogSubscribeTimeout = 5 * time.Second
	computeLogKeepAlive        = 15 * time.Second
	computeLogChannelTimeout   = time.Second
	computeTopicDecimalBase    = 10
)

type runtimeLogEntry struct {
	protocol.ComputeRuntimeLog
	NodeID string `json:"node_id"`
}

var computeLogViewers = make(chan struct{}, computeLogViewerLimit)

var localComputeLogs = struct {
	sync.Mutex
	viewers map[uint]map[chan string]struct{}
}{viewers: make(map[uint]map[chan string]struct{})}

func computeLogTopic(projectID uint) string {
	return db.PrefixedKey("compute:runtime_logs:" + strconv.FormatUint(uint64(projectID), computeTopicDecimalBase))
}

// ForwardRuntimeLogs attributes guest output using the authenticated executor's assignments.
func ForwardRuntimeLogs(ctx context.Context, exec ExecutorContext, entries []protocol.ComputeRuntimeLog) error {
	assignments, err := ListAssignments(ctx, exec)
	if err != nil {
		return err
	}
	projects := make(map[uint]uint, len(assignments))
	for _, assignment := range assignments {
		projects[assignment.ID] = assignment.ProjectID
	}
	batches := make(map[uint][]runtimeLogEntry)
	for _, entry := range entries {
		if projectID := projects[entry.DeploymentID]; projectID != 0 {
			batches[projectID] = append(batches[projectID], runtimeLogEntry{
				ComputeRuntimeLog: entry,
				NodeID:            exec.NodeID,
			})
		}
	}
	for projectID, batch := range batches {
		payload, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		if client := db.Redis; client != nil {
			if err := client.Publish(ctx, computeLogTopic(projectID), protocol.RuntimeLogPayload(payload)).Err(); err != nil {
				return errors.New("publish compute runtime logs")
			}
			continue
		}
		localComputeLogs.Lock()
		for viewer := range localComputeLogs.viewers[projectID] {
			select {
			case viewer <- string(payload):
			default:
				delete(localComputeLogs.viewers[projectID], viewer)
				close(viewer)
			}
		}
		localComputeLogs.Unlock()
	}
	return nil
}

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
	user, ok := oauth.GetFromContext[*model.User](c, oauth.UserObjKey)
	if !ok || user == nil {
		response.AbortUnauthorized(c, "computeOperatorRequired")
		return
	}
	ctx := c.Request.Context()
	project, err := GetProject(db.WithPrimaryReads(ctx), projectID)
	if err == nil && project.OwnerUserID != user.ID {
		err = ErrNotFound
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

	local, remote, unsubscribe, err := subscribeComputeLogs(ctx, projectID)
	if err != nil {
		logger.WarnF(ctx, "subscribe to compute runtime logs: %v", err)
		response.AbortWithError(c, http.StatusServiceUnavailable, "computeRuntimeLogsUnavailable")
		return
	}
	defer unsubscribe()
	streamComputeLogs(c, local, remote)
}

func subscribeComputeLogs(ctx context.Context, projectID uint) (<-chan string, <-chan *redis.Message, func(), error) {
	if db.Redis == nil {
		frames, closeSubscription := subscribeLocalComputeLogs(projectID)
		return frames, nil, closeSubscription, nil
	}
	subscription := db.Redis.Subscribe(ctx, computeLogTopic(projectID))
	closeSubscription := func() {
		if err := subscription.Close(); err != nil {
			logger.DebugF(ctx, "close compute runtime logs subscription: %v", err)
		}
	}
	ready, cancel := context.WithTimeout(ctx, computeLogSubscribeTimeout)
	defer cancel()
	if _, err := subscription.Receive(ready); err != nil {
		closeSubscription()
		return nil, nil, nil, err
	}
	remote := subscription.Channel(redis.WithChannelSize(computeLogQueueSize), redis.WithChannelSendTimeout(computeLogChannelTimeout))
	return nil, remote, closeSubscription, nil
}

func subscribeLocalComputeLogs(projectID uint) (<-chan string, func()) {
	frames := make(chan string, computeLogQueueSize)
	localComputeLogs.Lock()
	if localComputeLogs.viewers[projectID] == nil {
		localComputeLogs.viewers[projectID] = make(map[chan string]struct{})
	}
	localComputeLogs.viewers[projectID][frames] = struct{}{}
	localComputeLogs.Unlock()
	return frames, func() {
		localComputeLogs.Lock()
		delete(localComputeLogs.viewers[projectID], frames)
		if len(localComputeLogs.viewers[projectID]) == 0 {
			delete(localComputeLogs.viewers, projectID)
		}
		localComputeLogs.Unlock()
	}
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
