// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package lifecycle

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func resetHooksForTest(t *testing.T) {
	t.Helper()
	mu.Lock()
	prev := hooks
	prevBegin := beginCallbacks
	hooks = nil
	beginCallbacks = nil
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		hooks = prev
		beginCallbacks = prevBegin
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
