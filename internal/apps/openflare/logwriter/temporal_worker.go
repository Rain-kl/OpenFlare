// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/behavior"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/batchwriter"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// The commit callback can only offer a summary. Neither scenario evaluation
// nor a blocked evidence flush can wait on the durable receipt path.
type temporalWorker struct {
	signals         *logstore.RequestSignals
	writer          *batchwriter.Writer[m.TemporalEvidence]
	cancel          context.CancelFunc
	done            chan struct{}
	detectorRunning atomic.Bool
	scoring         atomic.Bool
	failed          atomic.Bool
	speed           atomic.Int64
}

func flushTemporal(ctx context.Context, sink logstore.AccessLogStore, rows []m.TemporalEvidence) error {
	// WriteActive fences database switches with a primary transaction. Bound
	// the time spent inside its callback well below the 200 ms receipt read
	// budget, including when a remote evidence store becomes unavailable.
	const budget = 75 * time.Millisecond
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return sink.BatchInsertTemporal(ctx, rows)
}

func startTemporalWorker(parent context.Context, writer *batchwriter.Writer[m.TemporalEvidence]) *temporalWorker {
	const maxSignals = 8192
	ctx, cancel := context.WithCancel(parent)
	w := &temporalWorker{signals: logstore.NewRequestSignals(maxSignals), cancel: cancel, done: make(chan struct{})}
	w.signals.Pause(true)
	w.writer = writer
	w.writer.Start(parent)
	go w.run(ctx)
	return w
}

const rateScale = 1000

// IntelligenceRuntime describes the workers on the serving controller.
func IntelligenceRuntime() (live, scoring, failed bool, rate float64) {
	if temporal == nil {
		return false, false, false, 0
	}
	return temporal.Stats().Running, temporal.scoring.Load(), temporal.failed.Load(), float64(temporal.speed.Load()) / rateScale
}

func (w *temporalWorker) run(ctx context.Context) {
	defer close(w.done)
	var stop context.CancelFunc
	pause := func() {
		w.signals.Pause(true)
		if stop != nil {
			stop()
			stop = nil
		}
		for len(w.signals.Input()) > 0 {
			<-w.signals.Input()
		}
	}
	defer pause()
	const interval = 3 * time.Second
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		timer.Reset(interval)
		values, err := settings.PrimaryValues(ctx, []string{model.ConfigKeyIntelligenceEngineEnabled})
		if err != nil {
			if ctx.Err() == nil {
				logger.ErrorF(ctx, "[OpenFlare] read intelligence policy: %v", err)
			}
			continue
		}
		if values[model.ConfigKeyIntelligenceEngineEnabled] != "true" {
			pause()
			continue
		}
		if stop != nil {
			continue
		}
		stop = w.resume(ctx)
	}
}

func (w *temporalWorker) resume(ctx context.Context) func() {
	run, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() {
		defer w.detectorRunning.Store(false)
		ready := func() { w.detectorRunning.Store(true) }
		if err := behavior.Run(run, w.signals, w.accept, ready); err != nil {
			logger.ErrorF(run, "[OpenFlare] temporal analysis unavailable: %v", err)
		}
	})
	w.signals.Pause(false)
	workers.Go(func() { w.backfill(run) })
	return func() {
		cancel()
		workers.Wait()
	}
}

func (w *temporalWorker) backfill(ctx context.Context) {
	w.speed.Store(0)
	w.failed.Store(false)
	w.scoring.Store(true)
	defer w.scoring.Store(false)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		const timeout = 30 * time.Second
		page, cancel := context.WithTimeout(ctx, timeout)
		start := time.Now()
		more, n, err := security.AnalyzeNextPage(page)
		cancel()
		if ctx.Err() != nil {
			return
		}
		w.failed.Store(err != nil)
		const throttle = 100 * time.Millisecond
		const idle = 10 * time.Second
		if err != nil {
			logger.ErrorF(ctx, "[OpenFlare] IP assessment failed: %v", err)
			timer.Reset(idle)
			continue
		}
		if n == 0 {
			w.speed.Store(0)
		} else {
			w.speed.Store(int64(float64(n) * rateScale / (time.Since(start) + throttle).Seconds()))
		}
		if more {
			timer.Reset(throttle)
		} else {
			timer.Reset(idle)
		}
	}
}

// Stats reports the embedded detector and its evidence queue as one pipeline.
func (w *temporalWorker) Stats() batchwriter.Stats {
	stats := w.writer.Stats()
	stats.Running = stats.Running && w.detectorRunning.Load()
	return stats
}

func (w *temporalWorker) accept(e behavior.Evidence) {
	w.writer.TryEnqueue(m.TemporalEvidence{
		EvidenceID: e.ID, LoggedAt: e.EndedAt, StartedAtUnixUs: e.StartedAt.UnixMicro(), AvailableAtUnixUs: time.Now().UnixMicro(),
		NodeID: e.NodeID, SiteRouteID: e.SiteRouteID, Host: e.Host, RemoteAddr: e.IP.String(),
		Scenario: e.Scenario, ScenarioVersion: e.Version, EventCount: e.Count, RequestIDs: strings.Join(e.RequestIDs, ","),
	})
}

func (w *temporalWorker) stop(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.cancel()
	select {
	case <-w.done:
		return w.writer.Stop(ctx)
	case <-ctx.Done():
		return errors.Join(ctx.Err(), w.writer.Stop(ctx))
	}
}
