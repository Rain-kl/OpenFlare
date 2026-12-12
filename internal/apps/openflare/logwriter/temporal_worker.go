// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/behavior"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/batchwriter"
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
	w.writer = writer
	w.writer.Start(parent)
	go func() {
		defer close(w.done)
		defer w.detectorRunning.Store(false)
		ready := func() { w.detectorRunning.Store(true) }
		if err := behavior.Run(ctx, w.signals, w.accept, ready); err != nil {
			logger.ErrorF(ctx, "[OpenFlare] temporal analysis unavailable: %v", err)
		}
	}()
	return w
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
