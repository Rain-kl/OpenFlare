// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm"
)

type monthlyPartition struct {
	ManagedLeaf bool
	Name        string
	Qualified   string
	ObjectID    int64
	LowerTime   time.Time
	UpperTime   time.Time
}

func ensureMonthlyPartitions(gdb *gorm.DB, table string, from, to time.Time) error {
	return gdb.Transaction(func(tx *gorm.DB) error {
		// Read and extend the bounds under the same lock, including during concurrent startup.
		if err := tx.Exec("LOCK TABLE ONLY " + table + " IN SHARE UPDATE EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		rows, err := listMonthlyPartitions(tx, table, 0)
		if err != nil {
			return err
		}
		byMonth := make(map[time.Time]monthlyPartition, len(rows))
		for _, row := range rows {
			if month, ok := partitionNameMonth(table, row.Name); ok {
				byMonth[month] = row
			}
		}

		first, last := monthStartUTC(from), monthStartUTC(to)
		if existing, ok := byMonth[first]; ok && from.Before(existing.LowerTime) {
			first = first.AddDate(0, -1, 0)
		}
		if existing, ok := byMonth[last]; ok && !to.Before(existing.UpperTime) {
			last = last.AddDate(0, 1, 0)
		}
		for month := first; !month.After(last); month = month.AddDate(0, 1, 0) {
			if _, exists := byMonth[month]; exists {
				continue
			}
			next := month.AddDate(0, 1, 0)
			lower, upper := month, next
			// Join legacy partitions at their actual bounds, then resume at UTC month boundaries.
			if previous, ok := byMonth[month.AddDate(0, -1, 0)]; ok {
				lower = previous.UpperTime
			}
			if following, ok := byMonth[next]; ok {
				upper = following.LowerTime
			}
			stmt := fmt.Sprintf("CREATE TABLE %s_%s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')",
				table, month.Format("200601"), table, lower.UTC().Format(time.RFC3339Nano), upper.UTC().Format(time.RFC3339Nano))
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func monthStartUTC(value time.Time) time.Time {
	year, month, _ := value.UTC().Date()
	return time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
}

// Inventory every directly attached finite month for coverage, even in an archive
// schema. Only a same-schema ordinary leaf without separate ownership, filtering
// or external dependents is eligible for later pruning under locks.
func listMonthlyPartitions(gdb *gorm.DB, table string, oid int64) ([]monthlyPartition, error) {
	var rows []monthlyPartition
	q := `
SELECT c.relname AS name, format('%I.%I',n.nspname,c.relname) AS qualified,
       (c.relkind='r' AND c.relnamespace=p.relnamespace AND c.relowner=p.relowner
        AND NOT c.relrowsecurity
        AND NOT EXISTS (SELECT 1 FROM pg_inherits sub WHERE sub.inhparent=c.oid)
        AND NOT EXISTS (SELECT 1 FROM pg_depend dep WHERE dep.refclassid='pg_class'::regclass
                        AND dep.refobjid=c.oid AND dep.deptype='n')) AS managed_leaf,
       c.oid::bigint AS object_id, b.bounds[1]::timestamptz AS lower_time,
       b.bounds[2]::timestamptz AS upper_time
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
JOIN pg_namespace n ON n.oid = c.relnamespace
CROSS JOIN LATERAL (SELECT regexp_match(pg_get_expr(c.relpartbound, c.oid),
    $re$^FOR VALUES FROM \('([^']+)'\) TO \('([^']+)'\)$$re$) AS bounds) b
WHERE i.inhparent = to_regclass(?) AND c.relispartition AND NOT i.inhdetachpending
      AND b.bounds IS NOT NULL`
	args := []any{table}
	if oid != 0 {
		q += " AND c.oid = ?::oid"
		args = append(args, oid)
	}
	err := gdb.Raw(q, args...).Scan(&rows).Error
	return rows, err
}

func (p monthlyPartition) expired(table string, month time.Time) bool {
	nameMonth, ok := partitionNameMonth(table, p.Name)
	return p.ManagedLeaf && ok && nameMonth.Before(month) && !p.UpperTime.After(month)
}

// After the child lock, confirm the same named OID is still attached and
// prunable. A concurrent administrative rename or new dependent must win.
func (p monthlyPartition) stillPrunable(tx *gorm.DB, table string, month time.Time) (bool, error) {
	locked, err := listMonthlyPartitions(tx, table, p.ObjectID)
	if err != nil {
		return false, err
	}
	return len(locked) == 1 && locked[0].Qualified == p.Qualified && locked[0].expired(table, month), nil
}

// The pre-lock pass is only a performance filter. Bind DDL to the same OID,
// re-read bounds under the parent DDL lock, and lock the child before the
// final emptiness check (including direct partition writes).
func pruneMonthlyPartitions(db *gorm.DB, table string, before time.Time, emptyOnly bool) error {
	month := monthStartUTC(before)
	list, err := listMonthlyPartitions(db, table, 0)
	if err != nil {
		return err
	}
	nonempty := func(q *gorm.DB, p monthlyPartition) (bool, error) {
		var exists bool
		err := q.Raw("SELECT EXISTS (SELECT 1 FROM ONLY " + p.Qualified + ")").Scan(&exists).Error
		return exists, err
	}
	for _, candidate := range list {
		if !candidate.expired(table, month) {
			continue
		}
		if emptyOnly {
			keep, e := nonempty(db, candidate)
			if e != nil {
				return e
			}
			if keep {
				continue
			}
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			// WriteActive can supply an existing transaction: GORM creates a
			// savepoint and does not apply these TxOptions. A retained snapshot
			// could still see an empty child after a concurrent writer commits.
			var freshSnapshots bool
			if e := tx.Raw("SELECT current_setting('transaction_isolation') = 'read committed'").Scan(&freshSnapshots).Error; e != nil || !freshSnapshots {
				return e // no DDL on an unverified or repeatable snapshot
			}
			// DROP of an attached partition already requires ACCESS EXCLUSIVE
			// on its parent. Take that lock first to avoid a child->parent
			// upgrade deadlock with an insert routed through the parent.
			if e := tx.Exec("LOCK TABLE ONLY " + table + " IN ACCESS EXCLUSIVE MODE").Error; e != nil {
				return e
			}
			remaining, e := listMonthlyPartitions(tx, table, candidate.ObjectID)
			if e != nil {
				return e
			}
			if len(remaining) != 1 || !remaining[0].expired(table, month) {
				return nil
			}
			actual := remaining[0]
			if e = tx.Exec("LOCK TABLE ONLY " + actual.Qualified + " IN ACCESS EXCLUSIVE MODE").Error; e != nil {
				return e
			}
			authorized, e := actual.stillPrunable(tx, table, month)
			if e != nil || !authorized {
				return e
			}
			if emptyOnly {
				keep, e := nonempty(tx, actual)
				if e != nil || keep {
					return e
				}
			}
			return tx.Exec("DROP TABLE " + actual.Qualified + " RESTRICT").Error
		}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return fmt.Errorf("prune %s: %w", candidate.Qualified, err)
		}
	}
	return nil
}

// Expiry applies only to a complete historic partition. Chunks crossing the
// protected month boundary remain available to normal inserts and row cleanup.
func (s *gormLogStore) DropExpiredPartitions(ctx context.Context, cutoff time.Time) error {
	if !isPostgresDialect(s.db) {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	if err := pruneMonthlyPartitions(s.db.WithContext(ctx), analyticsmodel.NodeAccessLog{}.TableName(), cutoff, false); err != nil {
		return err
	}
	if err := pruneMonthlyPartitions(s.db.WithContext(ctx), analyticsmodel.RequestSecurityEvent{}.TableName(), cutoff, false); err != nil {
		return err
	}
	if err := pruneMonthlyPartitions(s.db.WithContext(ctx), analyticsmodel.RequestDetail{}.TableName(), cutoff, false); err != nil {
		return err
	}
	return pruneMonthlyPartitions(s.db.WithContext(ctx), analyticsmodel.TemporalEvidence{}.TableName(), cutoff, false)
}
