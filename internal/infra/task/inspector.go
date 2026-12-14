// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package task

import (
	"context"

	"github.com/hibiken/asynq"
)

// HasActiveWorkers reports whether at least one Asynq worker server is currently
// polling queue. It returns false without dialing Redis if Asynq is uninitialized.
func HasActiveWorkers(ctx context.Context, queue string) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if RedisOpt == nil && AsynqClient == nil {
		return false
	}
	opt := EnsureRedisOpt()
	if opt == nil {
		return false
	}
	if queue == "" {
		queue = QueueDefault
	}
	inspector := asynq.NewInspector(opt)
	defer func() { _ = inspector.Close() }()
	servers, err := inspector.Servers()
	if err != nil {
		return false
	}
	prefixed := PrefixedQueue(queue)
	for _, srv := range servers {
		if srv == nil {
			continue
		}
		if srv.Queues[queue] > 0 || srv.Queues[prefixed] > 0 {
			return true
		}
	}
	return false
}
