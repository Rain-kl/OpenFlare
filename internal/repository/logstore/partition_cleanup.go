// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm"
)

type monthlyPartition struct {
	Name      string
	LowerTime time.Time
	UpperTime time.Time
}

func ensureMonthlyPartitions(gdb *gorm.DB, table string, from, to time.Time) error {
	return gdb.Transaction(func(tx *gorm.DB) error {
		// Read and extend the bounds under the same lock, including during concurrent startup.
		if err := tx.Exec("LOCK TABLE ONLY " + table + " IN SHARE UPDATE EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		var rows []monthlyPartition
		if err := tx.Raw(`
SELECT c.relname AS name, b.bounds[1]::timestamptz AS lower_time,
       b.bounds[2]::timestamptz AS upper_time
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
CROSS JOIN LATERAL (SELECT regexp_match(pg_get_expr(c.relpartbound, c.oid),
    $re$^FOR VALUES FROM \('([^']+)'\) TO \('([^']+)'\)$$re$) AS bounds) b
WHERE i.inhparent = to_regclass(?) AND b.bounds IS NOT NULL`, table).Scan(&rows).Error; err != nil {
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

// listPartitionNames 列出 table 在当前 schema 下的全部直接分区表名（pg_inherits）。
func listPartitionNames(ctx context.Context, gdb *gorm.DB, table string) ([]string, error) {
	var names []string
	if err := gdb.WithContext(ctx).Raw(`
SELECT c.relname
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
JOIN pg_namespace n ON n.oid = p.relnamespace AND n.nspname = current_schema()
WHERE p.relname = ?`, table).Scan(&names).Error; err != nil {
		return nil, fmt.Errorf("list partitions of %s: %w", table, err)
	}
	return names, nil
}

// DropExpiredPartitions 直接删除完全过期的 PG 整月分区（避免 retention 清理逐行 DELETE）：
// 候选 = 月份早于 cutoff 月（按 cutoff 的 UTC 时刻取月，避免本地时区偏移超前误删）的分区，
// 且删除前校验分区内不存在 logged_at >= cutoff 的行（历史分区边界可能有时区偏移，
// 名称月份只能粗筛，必须以数据为准）；仅处理 of_node_access_logs
// （w_user_access_logs 由逐行清理和空分区回收处理）；迁移冻结期间（ensureWritable）
// 直接返回 ErrMigrating，避免对冻结源库整月 DROP 丢数据；CH/SQLite 为 no-op。
func (s *gormLogStore) DropExpiredPartitions(ctx context.Context, cutoff time.Time) error {
	if !isPostgresDialect(s.db) {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	table := analyticsmodel.NodeAccessLog{}.TableName()
	names, err := listPartitionNames(ctx, s.db, table)
	if err != nil {
		return err
	}
	cu := cutoff.UTC()
	cutoffMonth := monthStartUTC(cu)
	for _, name := range names {
		month, ok := partitionNameMonth(table, name)
		if !ok || !month.Before(cutoffMonth) {
			continue // 非法命名或当月/未来月分区，必须保留
		}
		// 数据校验：分区内仍有 logged_at >= cutoff 的行则保留（时区偏移下名称月份可能超前于真实边界）。
		var hasRetained int
		if err := s.db.WithContext(ctx).Raw("SELECT 1 FROM "+name+" WHERE logged_at >= ? LIMIT 1", cu).Scan(&hasRetained).Error; err != nil {
			return fmt.Errorf("check partition %s retained rows: %w", name, err)
		}
		if hasRetained == 1 {
			continue
		}
		if err := s.db.WithContext(ctx).Exec("DROP TABLE IF EXISTS " + name).Error; err != nil {
			return fmt.Errorf("drop expired partition %s: %w", name, err)
		}
	}
	return nil
}
