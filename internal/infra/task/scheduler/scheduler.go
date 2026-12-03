// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package scheduler 提供定时任务调度功能。
package scheduler

import (
	"context"
	"fmt"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/hibiken/asynq"
)

var (
	activeScheduler *asynq.Scheduler
	schedulerMutex  sync.Mutex
	quitChan        chan struct{}
)

// StartScheduler 启动调度器 (该函数阻塞，直到调度器退出)
func StartScheduler() error {
	schedulerMutex.Lock()
	if quitChan != nil {
		schedulerMutex.Unlock()
		return nil
	}
	done := make(chan struct{})
	quitChan = done
	schedulerMutex.Unlock()

	if err := ReloadScheduler(context.Background()); err != nil {
		StopScheduler()
		return fmt.Errorf("initial reload failed: %w", err)
	}

	signalCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	if waitForStop(done, signalCtx.Done()) {
		StopScheduler()
	}
	return nil
}

// StopScheduler 停止调度服务并解除 StartScheduler 阻塞
func StopScheduler() {
	schedulerMutex.Lock()
	defer schedulerMutex.Unlock()

	if activeScheduler != nil {
		activeScheduler.Shutdown()
		activeScheduler = nil
	}

	if quitChan != nil {
		close(quitChan)
		quitChan = nil
	}
}

// ReloadScheduler 重载调度器配置 (线程安全)
func ReloadScheduler(ctx context.Context) error {
	schedulerMutex.Lock()
	defer schedulerMutex.Unlock()

	// 1. 如果有运行中的调度器，先关闭它
	if activeScheduler != nil {
		activeScheduler.Shutdown()
		activeScheduler = nil
	}

	// 2. 从数据库载入启用的定时任务配置
	schedules, err := repository.ListActiveSchedules(ctx)
	if err != nil {
		return fmt.Errorf("load schedules from db failed: %w", err)
	}

	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return fmt.Errorf("failed to load location: %w", err)
	}

	// 3. 实例化新的调度器
	newScheduler := asynq.NewScheduler(
		task.EnsureRedisOpt(),
		&asynq.SchedulerOpts{
			Location: location,
		},
	)

	// 4. 遍历并注册任务
	for _, s := range schedules {
		meta := task.GetTaskMeta(s.TaskType)
		if meta == nil {
			continue // 忽略排程配置中无效的任务类型
		}

		t := task.NewScheduledTask(meta.AsynqTask, []byte(s.Payload), s.HideSuccessLog)

		if _, err := newScheduler.Register(
			s.Cron,
			t,
			asynq.MaxRetry(meta.MaxRetry),
			asynq.Queue(meta.Queue),
			asynq.Timeout(meta.Timeout),
		); err != nil {
			// 定时任务配置可能有误（如 Cron 格式不被 Asynq 识别），记录日志并跳过
			logger.ErrorF(ctx, "[Scheduler] Failed to register scheduled task id=%d name=%s: %v", s.ID, s.Name, err)
			continue
		}
	}

	// 5. 启动并替换全局调度器。进程信号由 StartScheduler 统一处理。
	if err := newScheduler.Start(); err != nil {
		return fmt.Errorf("start scheduler failed: %w", err)
	}
	activeScheduler = newScheduler

	logger.InfoF(ctx, "[Scheduler] Reloaded schedules and registered %d active tasks", len(schedules))
	return nil
}

func waitForStop(done <-chan struct{}, signals <-chan struct{}) bool {
	select {
	case <-done:
		return false
	case <-signals:
		return true
	}
}
