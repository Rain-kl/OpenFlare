// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package topology

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

// ReadHandler returns a current inventory and observed connection snapshot.
// @Summary 查看节点网络拓扑
// @Tags openflare-network-tools
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=topology.Snapshot}
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/network-tools/topology [get]
func ReadHandler(c *gin.Context) {
	snapshot, err := read(c.Request.Context())
	if err != nil {
		logger.ErrorF(c.Request.Context(), "load network topology: %v", err)
		response.AbortInternal(c, "networkTopologyUnavailable")
		return
	}
	c.JSON(http.StatusOK, response.OK(snapshot))
}

const topologyInterval = 5 * time.Second

var streamSnapshot struct {
	sync.Mutex
	value *Snapshot
}

func readStreamSnapshot(ctx context.Context) (*Snapshot, error) {
	streamSnapshot.Lock()
	defer streamSnapshot.Unlock()
	if streamSnapshot.value != nil && time.Since(streamSnapshot.value.CapturedAt) < topologyInterval {
		return streamSnapshot.value, nil
	}
	ctx, cancel := context.WithTimeout(ctx, topologyInterval)
	defer cancel()
	value, err := read(ctx)
	if err == nil {
		streamSnapshot.value = value
	}
	return value, err
}

// StreamHandler sends current observations and then updates on one long-lived connection.
// @Summary 订阅网络拓扑观测
// @Description 通过 SSE 发送 topology 快照事件。断开后重连会收到最新快照。
// @Tags openflare-network-tools
// @Produce text/event-stream
// @Security SessionCookie
// @Success 200 {string} string "SSE 拓扑观测流"
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/network-tools/topology/events [get]
func StreamHandler(c *gin.Context) {
	ctx := c.Request.Context()
	snapshot, err := readStreamSnapshot(ctx)
	if err != nil {
		logStreamReadFailure(ctx, err)
		if ctx.Err() == nil {
			response.AbortInternal(c, "networkTopologyUnavailable")
		}
		return
	}
	send, closeStream := httpx.EventStream(c)
	defer closeStream()
	ticker := time.NewTicker(topologyInterval)
	defer ticker.Stop()

	for send("topology", snapshot) {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		snapshot, err = readStreamSnapshot(ctx)
		if err != nil {
			logStreamReadFailure(ctx, err)
			return
		}
	}
}

func logStreamReadFailure(ctx context.Context, err error) {
	if ctx.Err() == nil {
		logger.ErrorF(ctx, "stream network topology: %v", err)
	}
}
