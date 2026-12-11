// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// The report reads exactly one logical row per node/hour. Keep the two sums
// independent, so nodes that omitted total memory do not lower the average.
func (s *gormLogStore) ListMetricHourly(ctx context.Context, node string, since time.Time) ([]m.NodeMetricHourly, error) {
	return capacityReport(node, since, false, func(q string, args ...any) (capacityWindowRows, error) {
		return s.db.WithContext(ctx).Raw(q, args...).Rows()
	})
}
func (s *clickhouseLogStore) ListMetricHourly(ctx context.Context, node string, since time.Time) ([]m.NodeMetricHourly, error) {
	c, err := chConn()
	if err != nil {
		return nil, err
	}
	return capacityReport(node, since, true, func(q string, args ...any) (capacityWindowRows, error) { return c.Query(ctx, q, args...) })
}
func capacityReport(node string, since time.Time, ch bool, open func(string, ...any) (capacityWindowRows, error)) ([]m.NodeMetricHourly, error) {
	table := "of_node_capacity_hours"
	total := func(col string) string { return "sum(" + col + ")" }
	count := "count(*)"
	if ch {
		table += " FINAL"
		// Int64 summation wraps silently on ClickHouse. Refuse that report in
		// the same way as SQLite SUM / PostgreSQL NUMERIC-to-int64 scanning.
		total = func(col string) string { return "accurateCast(sum(toInt128(" + col + ")),'Int64')" }
		count = "toInt64(count())"
	}
	q := "SELECT hour, sum(cpu_usage_sum)/nullif(" + total("cpu_usage_count") + ",0), coalesce(sum(memory_usage_sum)/nullif(" + total("memory_usage_count") + ",0),0), " + total("network_rx_bytes") + "," + total("network_tx_bytes") + "," + total("disk_read_bytes") + "," + total("disk_write_bytes") + "," + count + " FROM " + table + " WHERE NOT baseline AND hour >= " + capacityFloorSQL
	var args []any
	if !since.IsZero() {
		q += " AND hour>=?"
		args = append(args, since.UTC().Truncate(time.Hour).Unix())
	}
	if node = strings.TrimSpace(node); node != "" {
		q += " AND node_id=?"
		args = append(args, node)
	}
	rows, e := open(q+" GROUP BY hour ORDER BY hour", args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	var out []m.NodeMetricHourly
	for rows.Next() {
		var h, n int64
		var row m.NodeMetricHourly
		if e = rows.Scan(&h, &row.AverageCPUUsagePercent, &row.AverageMemoryUsagePercent, &row.NetworkRxBytes, &row.NetworkTxBytes, &row.DiskReadBytes, &row.DiskWriteBytes, &n); e != nil {
			return nil, e
		}
		if n <= 0 || n > math.MaxInt || math.IsNaN(row.AverageCPUUsagePercent) || math.IsNaN(row.AverageMemoryUsagePercent) || math.IsInf(row.AverageCPUUsagePercent, 0) || math.IsInf(row.AverageMemoryUsagePercent, 0) {
			return nil, fmt.Errorf("invalid capacity report for hour %d", h)
		}
		row.Hour = time.Unix(h, 0).UTC()
		row.ReportedNodes = int(n)
		out = append(out, row)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
