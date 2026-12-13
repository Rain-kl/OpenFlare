// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package behavior turns committed, scoped request facts into observations.
// It does not issue verdicts or change WAF policy.
package behavior

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	maxFuture = 2 * time.Second
	// Wait for several ordinary heartbeat batches before sealing input.
	reorderDelay = 12 * time.Second
	maxPending   = 8192
	maxBuckets   = 2048
)

type pendingWindow struct {
	watermark int64
	items     []logstore.RequestSignal
	seen      map[string]logstore.RequestSignal
	recent    [maxPending]string
	next      int
	missed    uint64
}

// Membership in pending or the last maxPending emitted IDs covers overlapping
// batches. Once a timestamp is sealed it cannot reenter even after eviction.
func (w *pendingWindow) admit(s logstore.RequestSignal, now time.Time) {
	if prior, ok := w.seen[s.RequestID]; ok {
		// A forwarded copy has one origin even when received on another node.
		prior.NodeID = s.NodeID
		if prior != s && prior.RequestID != "" {
			w.missed++
			w.seen[s.RequestID] = logstore.RequestSignal{}
		}
		return
	}
	if len(w.items) == maxPending || s.StartedAtUnixUs <= w.watermark || s.StartedAtUnixUs <= now.Add(-reorderDelay).UnixMicro() || s.StartedAtUnixUs > now.Add(maxFuture).UnixMicro() {
		w.missed++
		return
	}
	w.items = append(w.items, s)
	w.seen[s.RequestID] = s
}

func (w *pendingWindow) seal(now time.Time, send func(logstore.RequestSignal)) {
	until := now.Add(-reorderDelay).UnixMicro()
	if until <= w.watermark {
		return
	}
	w.watermark = until
	slices.SortFunc(w.items, func(a, b logstore.RequestSignal) int {
		if byTime := cmp.Compare(a.StartedAtUnixUs, b.StartedAtUnixUs); byTime != 0 {
			return byTime
		}
		return cmp.Compare(a.RequestID, b.RequestID)
	})
	n := 0
	for _, s := range w.items {
		if s.StartedAtUnixUs > until {
			break
		}
		delete(w.seen, w.recent[w.next])
		w.recent[w.next] = s.RequestID
		w.next = (w.next + 1) % len(w.recent)
		n++
		if w.seen[s.RequestID].RequestID != "" {
			send(s)
		}
	}
	w.items = slices.Delete(w.items, 0, n)
}

// Run orders live, committed requests before dispatching them to the strategies.
func Run(ctx context.Context, signals *logstore.RequestSignals, emit func(Evidence), ready func()) error {
	var evictions atomic.Uint64
	detectors := strategies(ready, func() { evictions.Add(1) })
	err := detect(ctx, func(ctx context.Context, push func(logstore.RequestSignal)) error {
		w := pendingWindow{seen: make(map[string]logstore.RequestSignal)}
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		reportAt := time.Now().Add(time.Minute)
		var previous uint64
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case s := <-signals.Input():
				if slices.ContainsFunc(detectors, func(d Detector) bool { return d.Accept(s) }) {
					w.admit(s, time.Now())
				}
			case now := <-ticker.C:
				w.seal(now, push)
				if now.After(reportAt) {
					if n := evictions.Swap(0); n > 0 {
						logger.WarnF(ctx, "[OpenFlare] temporal observations incomplete: %d tracked windows evicted for capacity", n)
					}
					missed := signals.Dropped() + w.missed
					if missed != previous {
						logger.WarnF(ctx, "[OpenFlare] temporal detector missed %d request summaries (capacity, conflicting identity or event time)", missed-previous)
						previous = missed
					}
					reportAt = now.Add(time.Minute)
				}
			}
		}
	}, emit, detectors...)
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return nil
	}
	return err
}
