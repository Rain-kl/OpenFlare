// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm/clause"
)

// AccessRepair reports counts only. No request or response values belong
// in maintenance output. The confirmation covers the exact missing identities.
type AccessRepair struct {
	Requests, Events               int
	MissingRequests, MissingEvents int
	Fingerprint                    string
}

// Recovery is supported only on one unfiltered native store after all
// writers and cleanup jobs have stopped. Reject active server work as well;
// a cancelled client does not imply that its async buffer was drained.
const chRepairUnsafe = `SELECT
    (SELECT count() FROM system.row_policies WHERE database IN ('','*',currentDatabase(),'system')) +
    (SELECT count() FROM system.processes WHERE query_id!=currentQueryID() AND query_kind NOT IN ('Select','Show','Describe','Explain')) +
    (SELECT count() FROM system.asynchronous_inserts WHERE database=currentDatabase()) +
    (SELECT count() FROM system.mutations WHERE database=currentDatabase() AND is_done=0) +
    (SELECT count()!=5 FROM system.tables WHERE database=currentDatabase() AND (
        (name IN ('of_access_hour_store','of_node_access_logs','of_request_security_events') AND engine='MergeTree')
        OR (name='of_access_log_hourly' AND engine='SummingMergeTree')
        OR (name='of_access_log_hourly_mv' AND engine='MaterializedView'
            AND position(create_table_query,concat(' TO ',database,'.of_access_log_hourly ('))>0
            AND position(create_table_query,'rollup_input')>0)
    ))`

func checkRepairTarget(ctx context.Context) error {
	if len(db.NewClickHouseOptions(false).Addr) != 1 {
		return ErrDeliveryUnavailable
	}
	ch, err := chConn()
	if err != nil {
		return err
	}
	for _, q := range []string{"CHECK GRANT SHOW ACCESS ON *.*", "CHECK GRANT SELECT ON system.processes", "CHECK GRANT INSERT ON of_node_access_logs", "CHECK GRANT INSERT ON of_request_security_events"} {
		var allowed uint8
		if err := ch.QueryRow(ctx, q).Scan(&allowed); err != nil {
			return err
		}
		if allowed != 1 {
			return ErrDeliveryUnavailable
		}
	}
	var blocked uint64
	if err := ch.QueryRow(ctx, chRepairUnsafe+chExactReadSettings).Scan(&blocked); err != nil {
		return err
	}
	if blocked != 0 {
		return ErrDeliveryUnavailable
	}
	return nil
}

func checkRepairWindow(ctx context.Context, d AccessDelivery, rows []m.NodeAccessLog) error {
	var setting model.SystemConfig
	if err := db.DB(ctx).Take(&setting, "key=?", model.ConfigKeyLogRetentionDaysClickHouse).Error; err != nil {
		return err
	}
	days, err := strconv.Atoi(setting.Value)
	now := time.Now().UTC()
	if err != nil || days < 1 || !d.fresh(now) {
		return ErrDeliveryExpired
	}
	cutoff := now.AddDate(0, 0, -min(days, int(accessReplayWindow/(24*time.Hour))))
	for _, r := range rows {
		if r.LoggedAt.Before(cutoff) || r.LoggedAt.After(now.Add(accessMaxClockSkew)) {
			return ErrDeliveryExpired
		}
	}
	return nil
}

// RepairAccessDelivery runs only for an operator-provided original snapshot.
// Empty confirmation is a read-only preview. Applying it requires an exclusive
// maintenance window, the same snapshot, and the exact same missing row set.
func RepairAccessDelivery(ctx context.Context, d AccessDelivery, records []*model.OpenFlareAccessLog, sourceHash [sha256.Size]byte, confirmation string) (AccessRepair, error) {
	var report AccessRepair
	if db.InTx(ctx) || !db.Available(ctx) {
		return report, ErrDeliveryUnavailable
	}
	if err := d.validate(); err != nil {
		return report, err
	}
	rows := accessRows(records)
	if err := d.checkRows(rows); err != nil {
		return report, err
	}
	ctx = db.WithPrimaryReads(ctx)
	inspect := func(ctx context.Context, st *Store) error {
		ch, ok := st.AccessLogs.(*clickhouseLogStore)
		if !ok {
			return ErrDeliveryUnavailable
		}
		if err := checkRepairWindow(ctx, d, rows); err != nil {
			return err
		}
		if err := checkRepairTarget(ctx); err != nil {
			return err
		}
		var stored accessReceipt
		if err := db.DB(ctx).Where(accessReceiptKey, d.NodeID, d.BatchID).Take(&stored).Error; err != nil {
			return err
		}
		if stored.AccessDelivery != d || stored.PendingIDs == nil {
			return ErrDeliveryConflict
		}
		if err := restoreAccessIDs(ctx, ch, rows, *stored.PendingIDs, true); err != nil {
			return err
		}
		delta, err := inspectCHDelivery(ctx, rows)
		if err != nil {
			return err
		}
		report = delta.plan(rows, *stored.PendingIDs, sourceHash)
		if confirmation == "" {
			return nil
		}
		if report.Fingerprint != confirmation {
			return ErrDeliveryConflict
		}
		return resolveAccessReceipt(ctx, d, *stored.PendingIDs, func() error {
			if err := checkRepairTarget(ctx); err != nil {
				return err
			}
			if err := restoreAccessIDs(ctx, ch, rows, *stored.PendingIDs, true); err != nil {
				return err
			}
			if err := checkRepairWindow(ctx, d, rows); err != nil {
				return err
			}
			return delta.repair(ctx, ch, rows)
		})
	}
	err := repairAccessWindow(ctx, confirmation != "", inspect)
	return report, err
}

func repairAccessWindow(ctx context.Context, apply bool, inspect func(context.Context, *Store) error) error {
	if apply {
		return WriteActive(ctx, func(ctx context.Context, st *Store) error {
			// Upgrade the shared migration lock so no regular batch can
			// start while we compare and fill missing rows. SQLite's
			// transaction already owns the database write lock.
			var marker model.SystemConfig
			lock := clause.Locking{Strength: clause.LockingStrengthUpdate, Options: clause.LockingOptionsNoWait}
			if err := db.DB(ctx).Clauses(lock).Take(&marker, "key=?", logMigrationKey).Error; err != nil {
				return err
			}
			if marker.Value != "" {
				return ErrMigrating
			}
			return inspect(ctx, st)
		})
	}
	// Preview avoids even SQLite's nominal write-lock update.
	var current, marker model.SystemConfig
	if err := db.DB(ctx).Take(&current, "key=?", logDatabaseKey).Error; err != nil {
		return err
	}
	if err := db.DB(ctx).Take(&marker, "key=?", logMigrationKey).Error; err != nil {
		return err
	}
	if marker.Value != "" {
		return ErrMigrating
	}
	st, err := buildStore(ctx, current.Value, true)
	if err != nil {
		return err
	}
	return inspect(ctx, st)
}

func (delta chDeliveryDelta) plan(rows []m.NodeAccessLog, manifest string, sourceHash [sha256.Size]byte) AccessRepair {
	identities := fmt.Sprintf("%x:%s:%v:%q", sourceHash, manifest, slices.Sorted(maps.Keys(delta.requests)), slices.Sorted(maps.Keys(delta.events)))
	return AccessRepair{
		Requests: len(rows), Events: delta.observed + len(delta.events) + len(delta.requests) - len(rows),
		MissingRequests: len(delta.requests), MissingEvents: len(delta.events), Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte(identities))),
	}
}

func (delta chDeliveryDelta) repair(ctx context.Context, ch *clickhouseLogStore, rows []m.NodeAccessLog) error {
	// Preserve IDs. Never put an already-observed parent through the hourly
	// materialized view, even when its children are incomplete.
	if err := ch.insertRequestEvents(ctx, slices.Collect(maps.Values(delta.events))); err != nil {
		return err
	}
	if err := ch.insertRequestRows(ctx, slices.Collect(maps.Values(delta.requests)), false); err != nil {
		return err
	}
	if err := checkRepairTarget(ctx); err != nil {
		return err
	}
	after, err := inspectCHDelivery(ctx, rows)
	if err != nil {
		return err
	}
	return after.complete()
}
