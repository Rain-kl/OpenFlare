// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const accessHourRetentionDays = 90

// Query profiles may truncate ordinary analytics at read, group or time limits.
// A migration proof must fail on these limits. Do not increase the limits.
const chAccessPreflightSettings = ` SETTINGS max_bytes_before_external_group_by = 67108864,
read_overflow_mode = 'throw', group_by_overflow_mode = 'throw', timeout_overflow_mode = 'throw',
result_overflow_mode = 'throw'`

// The switch pages all raw rows with id > last, starting at zero. Check the
// complete source, not only retained hours, before touching the destination.
// External aggregation spills by hash bucket instead of holding all IDs in Go.
const chInvalidLogExportKeySQL = `
SELECT count() FROM (
    SELECT id FROM %s GROUP BY id
    HAVING id = 0 OR id > 9223372036854775807 OR count() > 1 LIMIT 1
)` + chAccessPreflightSettings

var errInvalidLogExportKeys = errors.New("log IDs must be unique positive signed 64-bit integers for migration")

// The incremental MV can outlive detail cleanup, and can count a second copy of
// the same detail. Compare all four persisted totals at their actual key. A
// matching total is not proof of an individual request's identity.
const chRawHourDifferenceSQL = `
SELECT count(), minOrNull(hour)
FROM (
    SELECT hour, node_id, host
    FROM (
        SELECT hour, node_id, host,
               sum(toInt128(request_count)) AS n, sum(toInt128(error_count)) AS e,
               sum(toInt128(bytes_sent)) AS b, sum(toInt128(request_length)) AS r
        FROM of_access_log_hourly WHERE hour >= ?
        GROUP BY hour, node_id, host
        UNION ALL
        SELECT toStartOfHour(logged_at) AS hour, node_id, host,
               -toInt128(count()) AS n, -toInt128(countIf(status_code >= 500)) AS e,
               -sum(toInt128(bytes_sent)) AS b, -sum(toInt128(request_length)) AS r
        FROM of_node_access_logs WHERE logged_at >= ?
        GROUP BY hour, node_id, host
    )
    GROUP BY hour, node_id, host
    HAVING sum(n) != 0 OR sum(e) != 0 OR sum(b) != 0 OR sum(r) != 0
)` + chAccessPreflightSettings

func chCheckLogExportKeys(ctx context.Context, table string) error {
	conn, err := chConn()
	if err != nil {
		return err
	}
	var invalid uint64
	if err := conn.QueryRow(ctx, fmt.Sprintf(chInvalidLogExportKeySQL, table)).Scan(&invalid); err != nil {
		return fmt.Errorf("validate log migration keys: %w", err)
	}
	if invalid != 0 {
		return errInvalidLogExportKeys
	}
	return nil
}

func (*clickhouseLogStore) CheckAccessLogExport(ctx context.Context, now time.Time) error {
	if err := chCheckLogExportKeys(ctx, "of_node_access_logs"); err != nil {
		return err
	}
	conn, err := chConn()
	if err != nil {
		return err
	}
	// CH expires the complete bucket at hour + 90 days, inclusively.
	first := now.UTC().AddDate(0, 0, -accessHourRetentionDays).Truncate(time.Hour).Add(time.Hour)
	var count uint64
	var earliest *time.Time
	if err := conn.QueryRow(ctx, chRawHourDifferenceSQL, first, first).Scan(&count, &earliest); err != nil {
		return fmt.Errorf("compare retained access hours with raw detail: %w", err)
	}
	if count != 0 {
		return fmt.Errorf("raw log copy would change %d access-hour buckets (first %s UTC); source is still active and destination is unchanged", count, earliest.UTC().Format(time.DateTime))
	}
	return nil
}
