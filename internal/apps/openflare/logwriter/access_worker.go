// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/redis/go-redis/v9"
)

const (
	accessIdlePoll     = 250 * time.Millisecond
	accessRetryDelay   = time.Second
	accessCommitBudget = 30 * time.Second
)

type accessWorker struct {
	active atomic.Pointer[AccessStream]
	cancel context.CancelFunc
	done   chan struct{}
	recent *dedupSet
}

func startAccessWorker(ctx context.Context, client redis.UniversalClient, secret string) *accessWorker {
	if client == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	w := &accessWorker{cancel: cancel, done: make(chan struct{}), recent: newDedupSet()}
	go w.run(ctx, client, secret)
	return w
}

func (w *accessWorker) publish(ctx context.Context, d logstore.AccessDelivery, rows []m.NodeAccessLog) error {
	if w == nil {
		return logstore.ErrDeliveryUnavailable
	}
	q := w.active.Load()
	if q == nil {
		return logstore.ErrDeliveryUnavailable
	}
	// Local suppression only saves repeated queue writes. It never returns a
	// receipt, and its loss on restart cannot change the database outcome.
	key := d.NodeID + ":" + d.BatchID + ":" + d.Digest
	if !w.recent.markIfNew(key) {
		return nil
	}
	if err := q.Publish(ctx, d, rows); err != nil {
		w.recent.unmark(key)
		return err
	}
	return nil
}

func (w *accessWorker) run(ctx context.Context, client redis.UniversalClient, secret string) {
	defer close(w.done)
	defer w.active.Store(nil)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		delay, err := w.step(ctx, client, secret)
		if err != nil && ctx.Err() == nil && !errors.Is(err, logstore.ErrMigrating) {
			// Database errors can contain the failing request. Do not log arguments.
			logger.WarnF(ctx, "[OpenFlare] access log delivery paused (%T)", err)
		}
		timer.Reset(delay)
	}
}

func (w *accessWorker) step(ctx context.Context, client redis.UniversalClient, secret string) (time.Duration, error) {
	q := w.active.Load()
	if q == nil {
		var err error
		q, err = NewAccessStream(ctx, client, secret)
		if err != nil {
			return accessRetryDelay, err
		}
		w.active.Store(q)
	}
	// Do not cancel an in-flight external write during normal shutdown.
	// A fixed budget shorter than the claim lease still bounds shutdown.
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), accessCommitBudget)
	defer cancel()
	progress, err := q.ConsumeOne(work, "controller-v1")
	if err != nil {
		if redis.HasErrorPrefix(err, "NOGROUP") {
			w.active.Store(nil)
		}
		return accessRetryDelay, err
	}
	if !progress {
		return accessIdlePoll, nil
	}
	return 0, nil
}

func (w *accessWorker) stop(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.cancel()
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
