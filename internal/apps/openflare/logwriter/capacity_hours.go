// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"errors"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	capacityIdlePoll = 10 * time.Second
	capacityBusyPoll = 100 * time.Millisecond
)

type capacitySweep struct {
	cursor  *m.CapacityHourKey
	revisit bool
}

// Finish the current keyset sweep before returning to a saturated hour. A bad
// or empty sweep alone must not create a hot retry loop.
func (s *capacitySweep) step(ctx context.Context) (time.Duration, error) {
	next, saturated, err := logstore.SweepCapacityHours(ctx, s.cursor)
	s.cursor = next
	if next != nil {
		s.revisit = s.revisit || saturated
		return capacityBusyPoll, err
	}
	revisit := s.revisit
	s.revisit = false
	if revisit && err == nil {
		return capacityBusyPoll, nil
	}
	return capacityIdlePoll, err
}

// StartCapacityHours runs beside the metric writer. The database records dirty
// identities before a raw insert succeeds; stopping or restarting the process
// loses only this keyset cursor. A short wake drains backlog without hot polling.
func StartCapacityHours(ctx context.Context) func(context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var sweep capacitySweep
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				wait, e := sweep.step(ctx)
				if e != nil && ctx.Err() == nil && !errors.Is(e, logstore.ErrMigrating) {
					logger.ErrorF(ctx, "capacity hour publication: %v", e)
				}
				timer.Reset(wait)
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
