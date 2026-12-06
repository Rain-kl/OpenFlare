// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/redis/go-redis/v9"
)

const (
	computeLogQueueSize        = 16
	computeLogSubscribeTimeout = 5 * time.Second
	computeLogChannelTimeout   = time.Second
	computeTopicDecimalBase    = 10
)

type runtimeLogEntry struct {
	protocol.ComputeRuntimeLog
	NodeID string `json:"node_id"`
}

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

// SubscribeRuntimeLogs subscribes to live runtime logs for projectID via Redis or in-memory dispatch.
func SubscribeRuntimeLogs(ctx context.Context, projectID uint) (<-chan string, <-chan *redis.Message, func(), error) {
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
