// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package logstore

import (
	"context"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

const (
	clickHouseLimitClause       = " LIMIT ?"
	clickHouseLimitOffsetClause = " LIMIT ? OFFSET ?"
)

// DDL TTL days for ClickHouse tables (must match goose ClickHouse migrations).
const (
	chTableTTLDaysNodeAccessLogs         = 90
	chTableTTLDaysNodeMetricSnapshots    = 30
	chTableTTLDaysNodePingRecords        = 30
	chTableTTLDaysUserAccessLogs         = 180
	chTableTTLDaysNetworkQualitySamples  = 30
	chTableTTLDaysDNSMetricSnapshots     = 30
	chTableTTLDaysComputeMetricSnapshots = 30
)

func countClickHouseRows(ctx context.Context, conn driver.Conn, countSQL string, countArgs []any) (int64, error) {
	var count uint64
	if err := conn.QueryRow(ctx, countSQL, countArgs...).Scan(&count); err != nil {
		return 0, fmt.Errorf("count clickhouse rows: %w", err)
	}
	return safeInt64Count(count), nil
}

func materializeTableTTL(ctx context.Context, conn driver.Conn, tableName string) error {
	sql := fmt.Sprintf("ALTER TABLE %s MATERIALIZE TTL", tableName)
	if err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("materialize ttl on %s: %w", tableName, err)
	}
	return nil
}

// tableTTLCutoff returns the UTC instant at which rows become eligible under a fixed day TTL.
func tableTTLCutoff(tableTTLDays int, now time.Time) time.Time {
	if tableTTLDays < 1 {
		tableTTLDays = 1
	}
	return now.UTC().Add(-time.Duration(tableTTLDays) * dayDuration)
}

func materializeExpiredByTableTTL(
	ctx context.Context,
	conn driver.Conn,
	tableName string,
	tableTTLDays int,
	countSQL string,
	countArgs []any,
) (int64, error) {
	_ = tableTTLDays
	count, err := countClickHouseRows(ctx, conn, countSQL, countArgs)
	if err != nil {
		return 0, err
	}
	if err := materializeTableTTL(ctx, conn, tableName); err != nil {
		return 0, err
	}
	return count, nil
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

func (s *clickhouseLogStore) chMaterializeTableTTL(ctx context.Context, tableName, timeColumn string, ttlDays int) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	conn, err := chConn()
	if err != nil {
		return 0, err
	}
	cutoff := tableTTLCutoff(ttlDays, time.Now())
	return materializeExpiredByTableTTL(
		ctx,
		conn,
		tableName,
		ttlDays,
		fmt.Sprintf("SELECT count() FROM %s WHERE %s < ?", tableName, timeColumn),
		[]any{cutoff},
	)
}
