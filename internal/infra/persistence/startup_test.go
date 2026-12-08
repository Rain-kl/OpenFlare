// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWaitForDependencyRecoversAfterTransientFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	attempts := 0
	err := waitForDependency(ctx, "fixture", func(context.Context) error {
		attempts++
		if attempts < 3 {
			return errors.New("dependency not ready")
		}
		return nil
	}, time.Millisecond)
	if err != nil || attempts != 3 {
		t.Fatalf("waitForDependency transient failure: attempts=%d err=%v; want 3, nil", attempts, err)
	}
}

func TestWaitForDependencyStopsAtDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := waitForDependency(ctx, "fixture", func(context.Context) error {
		return errors.New("dependency not ready")
	}, time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitForDependency deadline: err=%v; want context.DeadlineExceeded", err)
	}
}

func TestWaitForDependencyCancelsBlockedProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	attempts := 0
	err := waitForDependency(ctx, "fixture", func(probe context.Context) error {
		attempts++
		<-probe.Done()
		return probe.Err()
	}, time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
		t.Fatalf("blocked dependency probe: attempts=%d, err=%v; want one canceled probe", attempts, err)
	}
}
