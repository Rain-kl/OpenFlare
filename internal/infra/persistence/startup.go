// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"fmt"
	"log"
	"time"
)

const (
	dependencyStartupTimeout    = 90 * time.Second
	dependencyStartupRetryDelay = 5 * time.Second
	dependencyProbeTimeout      = 5 * time.Second
)

// waitForDependency is a bounded startup gate. It never allows callers to
// initialize migrations or consumers against a dependency that is not ready.
func waitForDependency(ctx context.Context, name string, ping func(context.Context) error, retryDelay time.Duration) error {
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%s startup wait ended: %w (last probe: %v)", name, err, lastErr)
		}
		probeCtx, cancel := context.WithTimeout(ctx, dependencyProbeTimeout)
		err := ping(probeCtx)
		cancel()
		if err == nil {
			return ctx.Err()
		}
		if lastErr == nil {
			log.Printf("[%s] waiting for dependency: %v", name, err)
		}
		lastErr = err
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}
