// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

const (
	clickHouseLimitClause       = " LIMIT ?"
	clickHouseLimitOffsetClause = " LIMIT ? OFFSET ?"
)

func countClickHouseRows(ctx context.Context, conn driver.Conn, countSQL string, countArgs []any) (int64, error) {
	var count uint64
	if err := conn.QueryRow(ctx, countSQL, countArgs...).Scan(&count); err != nil {
		return 0, fmt.Errorf("count clickhouse rows: %w", err)
	}
	return safeInt64Count(count), nil
}

func truncateClickHouseTable(ctx context.Context, conn driver.Conn, tableName string) (int64, error) {
	count, err := countClickHouseRows(ctx, conn, "SELECT count() FROM "+tableName, nil)
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	if err := conn.Exec(ctx, "TRUNCATE TABLE "+tableName); err != nil {
		return 0, fmt.Errorf("truncate %s: %w", tableName, err)
	}
	return count, nil
}

func (s *clickhouseLogStore) chTruncateTable(ctx context.Context, tableName string) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	conn, err := chConn()
	if err != nil {
		return 0, err
	}
	return truncateClickHouseTable(ctx, conn, tableName)
}

// chDeleteMatching marks expired rows for removal during later part merges.
func (s *clickhouseLogStore) chDeleteMatching(ctx context.Context, table, filter string, args ...any) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	conn, err := chConn()
	if err != nil {
		return 0, err
	}
	where := " FROM " + table + " WHERE " + filter
	count, err := countClickHouseRows(ctx, conn, "SELECT count()"+where, args)
	if err != nil || count == 0 {
		return 0, err
	}
	if err := conn.Exec(ctx, "DELETE"+where+" SETTINGS lightweight_deletes_sync = 1", args...); err != nil {
		return 0, fmt.Errorf("delete expired rows from %s: %w", table, err)
	}
	return count, nil
}
