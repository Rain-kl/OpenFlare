// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only
//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package worker

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestWorkerSIGTSTPStopsFetchingUntilShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	recorder := &shutdownRecorder{calls: make(chan string, 3)}
	signals := make(chan os.Signal, 2)
	done := make(chan struct{})
	go func() {
		waitForWorkerShutdown(ctx, recorder, signals)
		close(done)
	}()

	signals <- syscall.SIGTSTP
	expectWorkerCall(t, recorder.calls, "stop")
	select {
	case <-done:
		t.Fatal("SIGTSTP terminated the worker instead of draining it")
	default:
	}
	signals <- syscall.SIGTSTP // A second drain request must not stop twice.
	cancel()
	expectWorkerCall(t, recorder.calls, "shutdown")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not exit after cancellation")
	}
	select {
	case call := <-recorder.calls:
		t.Fatalf("unexpected extra worker call: %s", call)
	default:
	}
}
