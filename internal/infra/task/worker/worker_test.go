// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/stretchr/testify/assert"
)

func TestBuildQueuesFromConfig(t *testing.T) {
	prev := config.Config.Worker.Queues
	t.Cleanup(func() { config.Config.Worker.Queues = prev })

	config.Config.Worker.Queues = nil
	assert.Equal(t, map[string]int{task.QueueDefault: 1}, buildQueuesFromConfig())

	config.Config.Worker.Queues = []config.QueueConfig{
		{Name: "critical", Priority: 6},
		{Name: "default", Priority: 3},
		{Name: "", Priority: 5},
		{Name: "ignored_zero", Priority: 0},
	}
	assert.Equal(t, map[string]int{"critical": 6, "default": 3}, buildQueuesFromConfig())
}

// shutdownRecorder models the Asynq Stop/Shutdown lifecycle without a broker.
type shutdownRecorder struct {
	calls chan string
}

func (r *shutdownRecorder) Stop()     { r.calls <- "stop" }
func (r *shutdownRecorder) Shutdown() { r.calls <- "shutdown" }

func expectWorkerCall(t *testing.T, events <-chan string, expected string) {
	t.Helper()
	select {
	case got := <-events:
		if got != expected {
			t.Fatalf("worker call = %q, want %q", got, expected)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for worker %s", expected)
	}
}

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

func TestWorkerContextCancellationShutsDownWithoutSIGTSTP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	recorder := &shutdownRecorder{calls: make(chan string, 2)}
	done := make(chan struct{})
	go func() {
		waitForWorkerShutdown(ctx, recorder, make(chan os.Signal))
		close(done)
	}()
	cancel()
	expectWorkerCall(t, recorder.calls, "shutdown")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled worker did not exit")
	}
}
