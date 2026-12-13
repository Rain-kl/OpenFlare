// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"golang.org/x/sync/errgroup"
)

// Detector owns its state for one ordered stream. Accept must be pure and
// safe to call concurrently with Run. Run drains its input before returning.
type Detector interface {
	Accept(logstore.RequestSignal) bool
	Run(context.Context, <-chan logstore.RequestSignal, func(Evidence)) error
}

func strategies(ready func()) []Detector {
	return []Detector{crowdSec{ready: ready}, defaultScan()}
}

type source func(context.Context, func(logstore.RequestSignal)) error

// Each strategy gets its own bounded mailbox. Only the collector calls emit.
// Blocking here backpressures the analysis worker, never the commit callback.
func detect(ctx context.Context, read source, emit func(Evidence), detectors ...Detector) error {
	const inputCapacity, resultCapacity = 128, 64
	group, run := errgroup.WithContext(ctx)
	results := make(chan Evidence, resultCapacity)
	inputs := make([]chan logstore.RequestSignal, len(detectors))
	for i, d := range detectors {
		in := make(chan logstore.RequestSignal, inputCapacity)
		inputs[i] = in
		group.Go(func() error {
			return d.Run(run, in, func(e Evidence) {
				select {
				case results <- e:
				case <-run.Done():
				}
			})
		})
	}
	group.Go(func() error {
		defer func() {
			for _, in := range inputs {
				close(in)
			}
		}()
		return read(run, func(s logstore.RequestSignal) {
			for i, d := range detectors {
				if !d.Accept(s) {
					continue
				}
				select {
				case inputs[i] <- s:
				case <-run.Done():
					return
				}
			}
		})
	})
	done := make(chan error, 1)
	go func() { done <- group.Wait(); close(results) }()
	for e := range results {
		emit(e)
	}
	return <-done
}

type crowdSec struct{ ready func() }

func (crowdSec) Accept(s logstore.RequestSignal) bool {
	return s.LegacyID == 0 && s.SiteRouteID != 0 && (s.AttackRule || s.StatusCode == http.StatusTooManyRequests)
}

func (d crowdSec) Run(ctx context.Context, in <-chan logstore.RequestSignal, emit func(Evidence)) error {
	// A history page without any CrowdSec candidates needs no bucket runtime.
	var first logstore.RequestSignal
	if d.ready == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s, open := <-in:
			if !open {
				return nil
			}
			first = s
		}
	}
	e, err := loadEngine(emit)
	if err != nil {
		return err
	}
	defer e.close()
	if d.ready != nil {
		d.ready()
	} else if !e.add(ctx, first) {
		return errBucket
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case result := <-e.results:
			e.finish(result)
		case s, open := <-in:
			if !open {
				return nil
			}
			if !e.add(ctx, s) {
				return errBucket
			}
		}
	}
}

var errBucket = errors.New("cannot admit request to CrowdSec bucket")

// Replay uses the same strategies with fresh state. The caller supplies
// deduplicated event-time ordered records, including late arrivals.
func Replay(ctx context.Context, rows []logstore.RequestSignal, emit func(Evidence)) error {
	return detect(ctx, func(ctx context.Context, push func(logstore.RequestSignal)) error {
		for _, s := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			push(s)
		}
		return nil
	}, emit, strategies(nil)...)
}
