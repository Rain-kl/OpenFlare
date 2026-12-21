// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"golang.org/x/sync/errgroup"
)

// Detector owns its state for one ordered stream. Accept must be pure and
// safe to call concurrently with Run. Run drains its input before returning.
type Detector interface {
	Accept(logstore.RequestSignal) bool
	Run(context.Context, <-chan logstore.RequestSignal, func(Evidence)) error
}

func strategies(ready func(), evicted func()) []Detector {
	var report func()
	if ready != nil {
		const crowdEngines = 2 // Security/rate rules and HTTP probing/abuse scenarios.
		var loaded atomic.Uint32
		report = func() {
			if loaded.Add(1) == crowdEngines {
				ready()
			}
		}
	}
	return []Detector{
		crowdSec{ready: report, evicted: evicted},
		crowdSec{probing: true, ready: report, evicted: evicted},
	}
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

type crowdSec struct {
	ready   func()
	evicted func()
	probing bool
}

// CandidateScenario gives the detector and the scorer the same request
// population. A policy response cannot independently prove HTTP abuse.
func CandidateScenario(s logstore.RequestSignal) string {
	switch {
	case s.AttackRule && s.SiteRouteID != 0:
		return AttackRuleBurst
	case s.PolicyBlocked:
		return ""
	case s.StatusCode == http.StatusTooManyRequests && s.SiteRouteID != 0:
		return RateLimitBurst
	case s.Path == "" || StaticResource(s.Path):
		return ""
	case s.StatusCode == http.StatusUnauthorized && s.SiteRouteID != 0:
		return ClientErrorBurst
	case s.StatusCode == http.StatusMisdirectedRequest && s.SiteRouteID == 0:
		return UnroutedProbing
	case s.StatusCode == http.StatusBadRequest || s.StatusCode == http.StatusForbidden || s.StatusCode == http.StatusNotFound:
		return HTTPProbe
	}
	return ""
}

func (d crowdSec) Accept(s logstore.RequestSignal) bool {
	switch CandidateScenario(s) {
	case HTTPProbe, UnroutedProbing, ClientErrorBurst:
		return d.probing
	case AttackRuleBurst, RateLimitBurst:
		return !d.probing
	}
	return false
}

func (d crowdSec) openEngine(emit func(Evidence)) (*engine, error) {
	if d.probing {
		return loadProbingEngine(emit)
	}
	return loadEngine(emit)
}

func firstSignal(ctx context.Context, in <-chan logstore.RequestSignal) (logstore.RequestSignal, bool, error) {
	select {
	case <-ctx.Done():
		return logstore.RequestSignal{}, false, ctx.Err()
	case s, open := <-in:
		return s, open, nil
	}
}

func (d crowdSec) Run(ctx context.Context, in <-chan logstore.RequestSignal, emit func(Evidence)) error {
	// A history page without any CrowdSec candidates needs no bucket runtime.
	// Replay input is grouped; live streams can interleave scopes.
	replay := d.ready == nil && d.evicted == nil
	var first logstore.RequestSignal
	if replay {
		var open bool
		var err error
		first, open, err = firstSignal(ctx, in)
		if err != nil || !open {
			return err
		}
	}
	e, err := d.openEngine(emit)
	if err != nil {
		return err
	}
	defer e.close()
	e.evicted = d.evicted
	previous := first
	if d.ready != nil {
		d.ready()
	} else if replay && !e.add(ctx, first) {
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
			// Replay owns one complete scope at a time. Drain the previous
			// one before entering another, including queued final overflows.
			if replay && (s.SiteRouteID != previous.SiteRouteID || s.Host != previous.Host || s.IP != previous.IP) {
				e.close()
				previous = s
			}
			if !e.add(ctx, s) {
				return errBucket
			}
		}
	}
}

var errBucket = errors.New("cannot admit request to CrowdSec bucket")

// Replay takes ownership of the deduplicated page. Keeping independent
// scopes together prevents unrelated hosts from evicting a retained window.
// Event order within each scope matches the live stream.
func Replay(ctx context.Context, rows []logstore.RequestSignal, emit func(Evidence)) error {
	slices.SortFunc(rows, func(a, b logstore.RequestSignal) int {
		return cmp.Or(a.IP.Compare(b.IP), cmp.Compare(a.SiteRouteID, b.SiteRouteID), cmp.Compare(a.Host, b.Host),
			cmp.Compare(a.StartedAtUnixUs, b.StartedAtUnixUs), cmp.Compare(a.RequestID, b.RequestID))
	})
	return detect(ctx, func(ctx context.Context, push func(logstore.RequestSignal)) error {
		for _, s := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			push(s)
		}
		return nil
	}, emit, strategies(nil, nil)...)
}
