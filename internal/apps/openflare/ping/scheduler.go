// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package ping

import (
	"context"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/nodeops"

	ofws "github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

type pingScheduler struct {
	opMu         sync.Mutex
	mu           sync.Mutex
	shutdownOnce sync.Once
	started      bool
	reloadGen    uint64
	baseCtx      context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
}

var defaultScheduler = &pingScheduler{}

// StartScheduler starts the interval-grouped latency probe scheduler and registers shutdown cleanup.
func StartScheduler(ctx context.Context) {
	defaultScheduler.mu.Lock()
	if defaultScheduler.started {
		defaultScheduler.mu.Unlock()
		return
	}
	defaultScheduler.started = true
	defaultScheduler.baseCtx = context.WithoutCancel(ctx)
	defaultScheduler.mu.Unlock()

	defaultScheduler.shutdownOnce.Do(func() {
		lifecycle.OnShutdown("ping task scheduler", func(context.Context) error {
			StopScheduler()
			return nil
		})
	})

	ReloadSchedule(ctx)
}

// ReloadSchedule reloads all ping tasks from the database and restarts interval tickers.
func ReloadSchedule(ctx context.Context) {
	defaultScheduler.mu.Lock()
	if !defaultScheduler.started {
		defaultScheduler.mu.Unlock()
		return
	}
	defaultScheduler.reloadGen++
	gen := defaultScheduler.reloadGen
	defaultScheduler.mu.Unlock()

	tasks, err := nodeops.ListOpenFlarePingTasks(ctx)
	if err != nil {
		logger.WarnF(ctx, "[Ping] failed to load ping tasks for scheduler reload: %v", err)
		return
	}

	defaultScheduler.replaceLocked(gen, tasks) //nolint:contextcheck // scheduler goroutines outlive caller request context via baseCtx
}

// StopScheduler stops all active ping interval goroutines and waits for them to exit.
func StopScheduler() {
	defaultScheduler.opMu.Lock()
	defer defaultScheduler.opMu.Unlock()

	defaultScheduler.mu.Lock()
	cancel := defaultScheduler.cancel
	defaultScheduler.cancel = nil
	defaultScheduler.started = false
	defaultScheduler.reloadGen++
	defaultScheduler.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	defaultScheduler.wg.Wait()
}

func (s *pingScheduler) replaceLocked(gen uint64, tasks []*model.OpenFlarePingTask) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	if !s.started || gen != s.reloadGen {
		s.mu.Unlock()
		return
	}
	baseCtx := s.baseCtx
	prevCancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	s.wg.Wait()

	groups := make(map[int][]*model.OpenFlarePingTask)
	for _, task := range tasks {
		if task == nil || task.Interval < minPingIntervalSeconds || len(task.Clients) == 0 {
			continue
		}
		groups[task.Interval] = append(groups[task.Interval], task)
	}
	if len(groups) == 0 {
		return
	}

	if baseCtx == nil {
		baseCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(baseCtx)
	s.mu.Lock()
	if !s.started || gen != s.reloadGen {
		s.mu.Unlock()
		cancel()
		return
	}
	s.cancel = cancel
	for intervalSec, groupTasks := range groups {
		interval := time.Duration(intervalSec) * time.Second
		cloned := append([]*model.OpenFlarePingTask(nil), groupTasks...)
		s.wg.Add(1)
		go s.runIntervalLoop(runCtx, interval, cloned)
	}
	s.mu.Unlock()
}

func (s *pingScheduler) runIntervalLoop(ctx context.Context, interval time.Duration, tasks []*model.OpenFlarePingTask) {
	defer s.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			logger.ErrorF(ctx, "[Ping] interval scheduler panic recovered: %v", r)
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickCtx, cancel := context.WithTimeout(ctx, interval)
			for _, task := range tasks {
				dispatchTaskToLocalAgents(tickCtx, task)
			}
			cancel()
		}
	}
}

// dispatchTaskToLocalAgents dispatches a ping task only to edge nodes connected to this API replica,
// preventing duplicate probe dispatches in multi-replica deployments.
func dispatchTaskToLocalAgents(ctx context.Context, task *model.OpenFlarePingTask) {
	dispatch := protocol.PingTaskDispatch{
		PingTaskID: uint64(task.ID),
		PingType:   task.Type,
		PingTarget: task.Target,
	}
	for _, nodeID := range task.Clients {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if !ofws.IsAgentConnected(nodeID) {
			continue
		}
		ofws.DispatchPingTask(ctx, nodeID, dispatch)
	}
}
