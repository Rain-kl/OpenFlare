// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Query profiles may truncate ordinary analytics at read, group or time limits.
// A migration proof must fail on these limits. Do not increase the limits.
const chAccessPreflightSettings = chExactReadSettings + ", max_bytes_before_external_group_by = 67108864"

// The switch pages all raw rows with id > last, starting at zero. Check the
// complete source, not only retained hours, before touching the destination.
// External aggregation spills by hash bucket instead of holding all IDs in Go.
const chInvalidLogExportKeySQL = `
SELECT count() FROM (
    SELECT id FROM %s GROUP BY id
    HAVING id = 0 OR id > 9223372036854775807 OR count() > 1 LIMIT 1
)` + chAccessPreflightSettings

var errInvalidLogExportKeys = errors.New("log IDs must be unique positive signed 64-bit integers for migration")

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

func (*clickhouseLogStore) CheckAccessLogExport(ctx context.Context, _ time.Time) error {
	if err := chCheckLogExportKeys(ctx, "of_node_access_logs"); err != nil {
		return err
	}
	conn, err := chConn()
	if err != nil {
		return err
	}
	return validateEventExport(func(q string) (int64, error) {
		return countClickHouseRows(ctx, conn, q+chAccessPreflightSettings+",count_distinct_implementation='uniqExact'", nil)
	})
}

func (*clickhouseLogStore) CheckObservabilityExport(ctx context.Context) error {
	return checkObservabilityKeys(ctx, chCheckLogExportKeys)
}
