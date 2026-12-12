// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

type capacityRevisionConflict struct{ floor int64 }

func (e *capacityRevisionConflict) Error() string {
	return fmt.Sprintf("stale or conflicting capacity writer revision; observed floor %d", e.floor)
}

// The shared active-store fence protects a flush against switching. PG permits
// several such transactions at once, so guard a node's two adjacent hours
// together. A hash collision serializes two nodes; it never merges their data.
// On SQLite WriteActive already holds the only writer lock.
func lockCapacityNode(ctx context.Context, node string) error {
	tx := db.DB(ctx)
	switch tx.Name() {
	case dbNameSQLite:
		return nil
	case dbNamePostgres:
		h := fnv.New32a()
		_, _ = h.Write([]byte(node))
		// A two-key advisory namespace separate from all one-key platform locks.
		const capacityNamespace = int32(0x4f464350)
		return tx.Exec("SELECT pg_advisory_xact_lock(?,?)", capacityNamespace, int32(h.Sum32()&math.MaxInt32)).Error
	default:
		return errors.New("unsupported capacity control database")
	}
}

// PublishPendingCapacityHour processes at most one bounded durable page; call
// again for more work; the background sweep retries durable pending signatures.
// Reserve a new fence before opening the external-write transaction; if a bucket
// imported from a previously active store already carries a larger fence, jump
// to the observed maximum once, rather than advancing one ticket per retry.
func PublishPendingCapacityHour(ctx context.Context, key m.CapacityHourKey) (int, error) {
	if key.NodeID == "" || key.Hour < 0 || key.Hour > 253402297200 || key.Hour%3600 != 0 {
		return 0, errors.New("invalid pending capacity hour")
	}
	var floor int64
	for range 2 {
		rev, e := ReserveCapacityRevision(ctx, floor)
		if e != nil {
			return 0, e
		}
		n := 0
		e = WriteActive(ctx, func(tx context.Context, st *Store) error {
			if e := capacityLease(tx, false); e != nil {
				return e
			}
			if e := lockCapacityNode(tx, key.NodeID); e != nil {
				return e
			}
			var err error
			n, err = st.Observability.DrainFrozenCapacityPage(tx, key, rev)
			return err
		})
		if e == nil {
			return n, nil
		}
		var stale *capacityRevisionConflict
		if !errors.As(e, &stale) || stale.floor <= floor {
			return 0, e
		}
		floor = stale.floor
	}
	return 0, &capacityRevisionConflict{floor}
}

// All live raw projections and publications hold the shared capacity lease. The
// daily prune alone takes it exclusively to retain an unchanging predecessor.
// Writers already hold the log-database marker; always acquire locks in this order.
func capacityLease(ctx context.Context, exclusive bool) error {
	if !db.InTx(ctx) {
		return errors.New("capacity lease requires an active write transaction")
	}
	tx := db.DB(ctx)
	switch tx.Name() {
	case dbNameSQLite:
		return nil // WriteActive acquired the database write lock.
	case dbNamePostgres:
		q := "SELECT pg_advisory_xact_lock_shared(1329996625, -1)"
		if exclusive {
			q = "SELECT pg_advisory_xact_lock(1329996625, -1)"
		}
		return tx.Exec(q).Error
	default:
		return errors.New("unsupported capacity control database")
	}
}

// PruneActiveCapacity runs inside the existing daily WriteActive callback.
func PruneActiveCapacity(ctx context.Context, st *Store, now time.Time) error {
	if e := capacityLease(ctx, true); e != nil {
		return e
	}
	return st.Observability.PruneFrozenCapacityAt(ctx, now)
}

// SweepCapacityHours publishes one bounded page per dirty bucket. Returning the cursor on
// a bad bucket prevents one conflicting source identity starving other nodes.
// The boolean reports a full signature page successfully published in this slice.
// A caller can revisit it promptly after all other keys have had their turn.
func SweepCapacityHours(ctx context.Context, after *m.CapacityHourKey) (*m.CapacityHourKey, bool, error) {
	st, e := Active(ctx)
	if e != nil {
		return nil, false, e
	}
	const sweepPage = 64
	keys, e := st.Observability.ListPendingCapacityHours(ctx, 0, after, sweepPage)
	if e != nil || len(keys) == 0 {
		return nil, false, e
	}
	var errs []error
	var saturated bool
	for _, k := range keys {
		n, err := PublishPendingCapacityHour(ctx, k)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, ErrMigrating) {
				return nil, false, err
			}
			errs = append(errs, fmt.Errorf("publish capacity hour %d: %w", k.Hour, err))
		} else if n == capacityPendingPageSize {
			saturated = true
		}
	}
	return &keys[len(keys)-1], saturated, errors.Join(errs...)
}

// InsertActiveCapacitySnapshots is the live writer; migration replays use the explicit destination.
func InsertActiveCapacitySnapshots(ctx context.Context, st *Store, rows []m.NodeMetricSnapshot) error {
	if e := capacityLease(ctx, false); e != nil {
		return e
	}
	return st.Observability.BatchInsertNodeMetricSnapshots(ctx, rows)
}
