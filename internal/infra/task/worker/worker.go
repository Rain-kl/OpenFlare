// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package worker 提供 Asynq 任务处理服务器。
package worker

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/hibiken/asynq"
)

// workerShutdownTimeout Worker 优雅关闭超时时间
const workerShutdownTimeout = 3 * time.Minute

// StartWorker 启动任务处理服务器
func StartWorker(ctx context.Context) error {
	select {
	case <-ctx.Done():
		// Cancellation before startup is a normal shutdown.
		return nil
	default:
	}
	asynqServer := asynq.NewServer(
		task.EnsureRedisOpt(),
		asynq.Config{
			Concurrency:     config.Config.Worker.Concurrency,
			ShutdownTimeout: workerShutdownTimeout,
			Queues:          buildQueuesFromConfig(),
			StrictPriority:  config.Config.Worker.StrictPriority,
		},
	)

	// 统一使用 task.ProcessTask 处理所有任务类型，内部自动分发到对应的 TaskHandler 实现
	mux := asynq.NewServeMux()
	for _, taskName := range task.GetRegisteredAsynqTasks() {
		mux.HandleFunc(taskName, task.ProcessTask)
	}

	drain := make(chan os.Signal, 1)
	signal.Notify(drain, syscall.SIGTSTP)
	defer signal.Stop(drain)
	if err := asynqServer.Start(mux); err != nil {
		return err
	}
	waitForWorkerShutdown(ctx, asynqServer, drain)
	return nil
}

// workerLifecycle keeps the signal contract testable independently of Redis.
type workerLifecycle interface {
	Stop()
	Shutdown()
}

func waitForWorkerShutdown(ctx context.Context, server workerLifecycle, drain <-chan os.Signal) {
	for {
		select {
		case <-ctx.Done():
			server.Shutdown()
			return
		case <-drain:
			// SIGTSTP stops fetching tasks without terminating the worker.
			// Disable repeated Stop before it can block while active tasks finish.
			drain = nil
			server.Stop()
		}
	}
}

// buildQueuesFromConfig 从配置构建队列映射
func buildQueuesFromConfig() map[string]int {
	queues := make(map[string]int)

	if len(config.Config.Worker.Queues) > 0 {
		for _, q := range config.Config.Worker.Queues {
			if q.Name != "" && q.Priority > 0 {
				queues[q.Name] = q.Priority
			}
		}
	}

	if len(queues) == 0 {
		queues = map[string]int{
			task.QueueDefault: 1,
		}
	}

	return queues
}
