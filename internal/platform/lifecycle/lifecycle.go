// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package lifecycle manages global application and business component shutdown hooks.
package lifecycle

import (
	"context"
	"log"
	"sync"
	"sync/atomic"

	"github.com/Rain-kl/OpenFlare/pkg/util"
)

// Phase orders graceful shutdown hooks sequentially across dependency layers.
type Phase int

const (
	// PhaseFlush flushes edge buffers into downstream writers (e.g. collectors).
	PhaseFlush Phase = iota
	// PhaseDrain stops application background loops and flushes storage pipelines.
	PhaseDrain
	// PhaseInfra closes low-level connections, listeners, and transport clients.
	PhaseInfra
)

// ShutdownFunc defines the signature for a graceful shutdown callback.
type ShutdownFunc func(ctx context.Context) error

type hook struct {
	name  string
	phase Phase
	fn    ShutdownFunc
}

var (
	hooks          []hook
	beginCallbacks []func()
	shuttingDown   atomic.Bool
	mu             sync.Mutex
)

// ShuttingDown reports whether process shutdown has begun.
func ShuttingDown() bool {
	return shuttingDown.Load()
}

// ResetForTest clears shuttingDown state in unit tests.
func ResetForTest() {
	shuttingDown.Store(false)
}

// OnBeginShutdown registers a lightweight callback triggered immediately when HTTP server shutdown begins
// (for example, cancelling active SSE streams so http.Server.Shutdown does not wait for idle timeouts).
func OnBeginShutdown(fn func()) {
	if fn == nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	beginCallbacks = append(beginCallbacks, fn)
}

// BeginShutdown invokes all registered immediate shutdown callbacks.
func BeginShutdown() {
	shuttingDown.Store(true)

	mu.Lock()
	callbacks := make([]func(), len(beginCallbacks))
	copy(callbacks, beginCallbacks)
	mu.Unlock()

	for _, fn := range callbacks {
		fn()
	}
}

// OnShutdown registers a callback in PhaseDrain to be run during graceful shutdown.
func OnShutdown(name string, fn ShutdownFunc) {
	OnShutdownPhase(name, PhaseDrain, fn)
}

// OnShutdownPhase registers a callback in the specified shutdown phase.
func OnShutdownPhase(name string, phase Phase, fn ShutdownFunc) {
	if fn == nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	hooks = append(hooks, hook{name: name, phase: phase, fn: fn})
}

// Stop executes registered shutdown hooks phase-by-phase (PhaseFlush -> PhaseDrain -> PhaseInfra),
// running hooks within each phase concurrently while honoring context deadlines.
func Stop(ctx context.Context) {
	shuttingDown.Store(true)

	mu.Lock()
	localHooks := make([]hook, len(hooks))
	copy(localHooks, hooks)
	mu.Unlock()

	for _, phase := range []Phase{PhaseFlush, PhaseDrain, PhaseInfra} {
		if ctx.Err() != nil {
			log.Printf("[Lifecycle] shutdown timed out: %v\n", ctx.Err())
			return
		}
		var phaseHooks []hook
		for _, h := range localHooks {
			if h.phase == phase {
				phaseHooks = append(phaseHooks, h)
			}
		}
		if len(phaseHooks) == 0 {
			continue
		}
		if !stopPhase(ctx, phaseHooks) {
			log.Printf("[Lifecycle] shutdown timed out: %v\n", ctx.Err())
			return
		}
	}
	log.Println("[Lifecycle] all services stopped gracefully")
}

func stopPhase(ctx context.Context, phaseHooks []hook) bool {
	var wg sync.WaitGroup
	for _, h := range phaseHooks {
		wg.Add(1)
		go func(name string, fn ShutdownFunc) {
			defer wg.Done()
			log.Printf("[Lifecycle] stopping %s...\n", name)
			if err := fn(ctx); err != nil {
				log.Printf("[Lifecycle] stop %s failed: %v\n", name, err)
			} else {
				log.Printf("[Lifecycle] %s stopped successfully\n", name)
			}
		}(h.name, h.fn)
	}

	done := make(chan struct{})
	util.Go(func() {
		wg.Wait()
		close(done)
	})

	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}
