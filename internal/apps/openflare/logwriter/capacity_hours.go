// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	capacityIdlePoll = 10 * time.Second
	capacityBusyPoll = 100 * time.Millisecond
)

// StartCapacityHours runs beside the metric writer. The database records dirty
// identities before a raw insert succeeds; stopping or restarting the process
// loses only this keyset cursor. A short wake drains backlog without hot polling.
func StartCapacityHours(ctx context.Context) func(context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var sweep logstore.CapacitySweep
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				busy, e := sweep.Step(ctx)
				if e != nil && ctx.Err() == nil && !errors.Is(e, logstore.ErrMigrating) {
					logger.ErrorF(ctx, "capacity hour publication: %v", e)
				}
				if busy {
					timer.Reset(capacityBusyPoll)
				} else {
					timer.Reset(capacityIdlePoll)
				}
			}
		}
	}()
	return func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}
}
