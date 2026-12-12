// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"math"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// ReserveCapacityRevision commits a capacity-only publication ticket on the
// relational control plane, even when ClickHouse owns the analytics data.
// Gaps after a crash are intentional. Never carry an uncommitted reservation
// into remote I/O: an abandoned write can finish after a different worker.
func ReserveCapacityRevision(ctx context.Context, after int64) (int64, error) {
	if after < 0 || after == math.MaxInt64 {
		return 0, errors.New("invalid or exhausted capacity publication floor")
	}
	if db.InTx(ctx) {
		return 0, errors.New("reserve capacity revision before entering the publication transaction")
	}
	ctx = db.WithPrimaryReads(ctx)
	if db.DB(ctx) == nil {
		return 0, errors.New("capacity publication primary is unavailable")
	}
	var revision int64
	err := db.WithinTx(ctx, func(tx context.Context) error {
		const query = `INSERT INTO of_control_capacity_publish_clock(singleton,revision) VALUES (1,?)
 ON CONFLICT(singleton) DO UPDATE SET revision=CASE
 WHEN excluded.revision>of_control_capacity_publish_clock.revision THEN excluded.revision
 ELSE of_control_capacity_publish_clock.revision+1 END
 WHERE of_control_capacity_publish_clock.revision<9223372036854775807 RETURNING revision`
		rs := db.DB(tx).Raw(query, max(after, 1)+1).Scan(&revision)
		if rs.Error != nil {
			return rs.Error
		}
		if rs.RowsAffected != 1 || revision <= after {
			return errors.New("capacity publication revision exhausted")
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return revision, nil
}
