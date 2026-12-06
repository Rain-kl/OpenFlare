// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package lifecycle

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resetHooksForTest(t *testing.T) {
	t.Helper()
	mu.Lock()
	prev := hooks
	prevBegin := beginCallbacks
	prevShuttingDown := shuttingDown.Load()
	hooks = nil
	beginCallbacks = nil
	shuttingDown.Store(false)
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		hooks = prev
		beginCallbacks = prevBegin
		shuttingDown.Store(prevShuttingDown)
		mu.Unlock()
	})
}

func TestBeginShutdownInvokesCallbacks(t *testing.T) {
	resetHooksForTest(t)

	var calls atomic.Int32
	OnBeginShutdown(func() { calls.Add(1) })
	OnBeginShutdown(nil)
	OnBeginShutdown(func() { calls.Add(1) })

	BeginShutdown()

	if got := calls.Load(); got != 2 {
		t.Fatalf("BeginShutdown invoked %d callbacks, want 2", got)
	}
}

func TestStopRunsAllHooksAndCompletes(t *testing.T) {
	resetHooksForTest(t)

	var calls atomic.Int32
	OnShutdown("ok-hook", func(context.Context) error {
		calls.Add(1)
		return nil
	})
	OnShutdown("err-hook", func(context.Context) error {
		calls.Add(1)
		return errors.New("boom")
	})

	Stop(context.Background())

	if got := calls.Load(); got != 2 {
		t.Fatalf("Stop executed %d hooks, want 2", got)
	}
}

func TestStopRespectsContextTimeout(t *testing.T) {
	resetHooksForTest(t)

	release := make(chan struct{})
	defer close(release)

	OnShutdown("slow-hook", func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start := time.Now()
	Stop(ctx)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Stop took %v despite 20ms deadline", elapsed)
	}
}

func TestStopExecutesPhasesInOrder(t *testing.T) {
	resetHooksForTest(t)

	var mu sync.Mutex
	var order []string
	record := func(step string) {
		mu.Lock()
		order = append(order, step)
		mu.Unlock()
	}

	OnShutdownPhase("infra", PhaseInfra, func(context.Context) error {
		record("infra")
		return nil
	})
	OnShutdown("drain", func(context.Context) error {
		record("drain")
		return nil
	})
	OnShutdownPhase("flush", PhaseFlush, func(context.Context) error {
		record("flush")
		return nil
	})

	Stop(context.Background())

	if !ShuttingDown() {
		t.Fatal("ShuttingDown() = false after Stop, want true")
	}
	want := []string{"flush", "drain", "infra"}
	if len(order) != len(want) {
		t.Fatalf("phase order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("phase order[%d] = %q, want %q (all=%v)", i, order[i], want[i], order)
		}
	}
}
