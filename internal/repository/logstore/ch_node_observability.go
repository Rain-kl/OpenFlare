// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func listCHNodeObservability[A any, M any](
	ctx context.Context,
	tableName, columns, opName string,
	filter analyticsmodel.NodeObservabilityFilter,
	extraSuffix string,
	scan func(driver.Rows) ([]A, error),
	convert func([]A) []*M,
) ([]*M, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	clause, args := buildCHNodeObservabilityFilterClause(filter, "captured_at")
	sql := fmt.Sprintf(`
SELECT %s
FROM %s
WHERE %s
ORDER BY %s%s`, columns, tableName, clause, chNodeObservabilityCapturedAtOrderClause(), extraSuffix)
	if filter.Limit > 0 {
		sql += clickHouseLimitClause
		args = append(args, filter.Limit)
	}
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}
	defer func() { _ = rows.Close() }()
	scanned, err := scan(rows)
	if err != nil {
		return nil, err
	}
	return convert(scanned), nil
}

func (s *clickhouseLogStore) ListMetricSnapshots(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareMetricSnapshot, error) {
	return listCHNodeObservability(
		ctx,
		analyticsmodel.NodeMetricSnapshot{}.TableName(),
		analyticsmodel.NodeMetricSnapshot{}.InsertColumns(),
		"list node metric snapshots",
		analyticsmodel.NodeObservabilityFilter{NodeID: nodeID, Since: since, Limit: limit},
		"",
		scanNodeMetricSnapshotRows,
		fromAnalyticsNodeMetricSnapshots,
	)
}

// ListLatestMetricSnapshots uses ClickHouse LIMIT 1 BY node_id so dashboard health does not depend on a global raw LIMIT.
func (s *clickhouseLogStore) ListLatestMetricSnapshots(ctx context.Context, nodeID string, since time.Time) ([]*model.OpenFlareMetricSnapshot, error) {
	return listCHLatestMetricSnapshots(ctx, analyticsmodel.NodeObservabilityFilter{NodeID: nodeID, Since: since})
}

func (s *clickhouseLogStore) ListLatestMetricSnapshotsByNodeIDs(ctx context.Context, nodeIDs []string, since time.Time) ([]*model.OpenFlareMetricSnapshot, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	return listCHLatestMetricSnapshots(ctx, analyticsmodel.NodeObservabilityFilter{NodeIDs: nodeIDs, Since: since})
}

func listCHLatestMetricSnapshots(ctx context.Context, filter analyticsmodel.NodeObservabilityFilter) ([]*model.OpenFlareMetricSnapshot, error) {
	return listCHNodeObservability(
		ctx,
		analyticsmodel.NodeMetricSnapshot{}.TableName(),
		analyticsmodel.NodeMetricSnapshot{}.InsertColumns(),
		"list latest node metric snapshots",
		filter,
		clickHouseLimit1ByNodeIDClause,
		scanNodeMetricSnapshotRows,
		fromAnalyticsNodeMetricSnapshots,
	)
}

//nolint:dupl // scan shapes differ by model fields; shared helper would obscure CH column mapping
func scanNodeMetricSnapshotRows(rows driver.Rows) ([]analyticsmodel.NodeMetricSnapshot, error) {
	var result []analyticsmodel.NodeMetricSnapshot
	for rows.Next() {
		var item analyticsmodel.NodeMetricSnapshot
		if err := rows.Scan(
			&item.ID,
			&item.NodeID,
			&item.CapturedAt,
			&item.CPUUsagePercent,
			&item.GPUUsagePercent,
			&item.MemoryUsedBytes,
			&item.MemoryTotalBytes,
			&item.SwapUsedBytes,
			&item.SwapTotalBytes,
			&item.Load1,
			&item.Load5,
			&item.Load15,
			&item.Temp,
			&item.StorageUsedBytes,
			&item.StorageTotalBytes,
			&item.DiskReadBytes,
			&item.DiskWriteBytes,
			&item.NetIn,
			&item.NetOut,
			&item.NetworkTxBytes,
			&item.NetworkRxBytes,
			&item.ProcessCount,
			&item.TCPConnections,
			&item.UDPConnections,
			&item.UptimeSeconds,
			&item.CreatedAt,
			&item.CapacityNaturalIdentity,
		); err != nil {
			return nil, fmt.Errorf("scan node metric snapshot row: %w", err)
		}
		item.CapturedAt = item.CapturedAt.UTC()
		item.CreatedAt = item.CreatedAt.UTC()
		result = append(result, item)
	}
	return result, nil
}

func (s *clickhouseLogStore) ListPingRecords(ctx context.Context, nodeID string, taskID uint, since time.Time, limit int) ([]*model.OpenFlarePingRecord, error) {
	clause, args := buildCHNodeObservabilityFilterClause(analyticsmodel.NodeObservabilityFilter{NodeID: nodeID, Since: since}, "recorded_at")
	if taskID > 0 {
		clause += " AND task_id = ?"
		args = append(args, uint64(taskID))
	}
	suffix := ""
	if limit > 0 {
		suffix = clickHouseLimitClause
		args = append(args, limit)
	}
	return listCHPingRecords(ctx, clause, suffix, args)
}

func (s *clickhouseLogStore) ListRecentPingRecordsByTask(ctx context.Context, tasks map[uint]analyticsmodel.PingTaskWindow, limit int) ([]*model.OpenFlarePingRecord, error) {
	clause, args := pingTaskNodesFilter(tasks)
	if clause == "" || limit <= 0 {
		return nil, nil
	}
	return listCHPingRecords(ctx, clause, " LIMIT ? BY node_id, task_id", append(args, limit))
}

func listCHPingRecords(ctx context.Context, clause, suffix string, args []any) ([]*model.OpenFlarePingRecord, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	sql := fmt.Sprintf(`
SELECT id, node_id, task_id, recorded_at, value, created_at
FROM %s
WHERE %s
ORDER BY recorded_at DESC, id DESC%s`, analyticsmodel.NodePingRecord{}.TableName(), clause, suffix)
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list node ping records: %w", err)
	}
	defer func() { _ = rows.Close() }()
	scanned, err := scanNodePingRecordRows(rows)
	if err != nil {
		return nil, err
	}
	return fromAnalyticsNodePingRecords(scanned), nil
}

func scanNodePingRecordRows(rows driver.Rows) ([]analyticsmodel.NodePingRecord, error) {
	var result []analyticsmodel.NodePingRecord
	for rows.Next() {
		var item analyticsmodel.NodePingRecord
		if err := rows.Scan(
			&item.ID,
			&item.NodeID,
			&item.TaskID,
			&item.RecordedAt,
			&item.Value,
			&item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan node ping record row: %w", err)
		}
		item.RecordedAt = item.RecordedAt.UTC()
		item.CreatedAt = item.CreatedAt.UTC()
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *clickhouseLogStore) ListNetworkQualitySamplesSince(ctx context.Context, since time.Time, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	return s.ListNetworkQualitySamplesPage(ctx, since, nil, 0, limit)
}

func (s *clickhouseLogStore) ListNetworkQualitySamplesPage(ctx context.Context, since time.Time, beforeTime *time.Time, beforeID uint64, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	clause, args := buildCHNodeObservabilityFilterClause(analyticsmodel.NodeObservabilityFilter{Since: since}, "captured_at")
	if beforeTime != nil && !beforeTime.IsZero() {
		ts := beforeTime.UTC()
		cursorClause := "(captured_at < ? OR (captured_at = ? AND id < ?))"
		if clause == "1" {
			clause = cursorClause
		} else {
			clause += " AND " + cursorClause
		}
		args = append(args, ts, ts, beforeID)
	}
	sql := fmt.Sprintf(`
SELECT %s
FROM %s
WHERE %s
ORDER BY captured_at DESC, id DESC`, analyticsmodel.NetworkQualitySample{}.InsertColumns(), analyticsmodel.NetworkQualitySample{}.TableName(), clause)
	if limit > 0 {
		sql += clickHouseLimitClause
		args = append(args, limit)
	}
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list network quality samples: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanNetworkQualitySampleRows(rows)
}

func scanNetworkQualitySampleRows(rows driver.Rows) ([]analyticsmodel.NetworkQualitySample, error) {
	var result []analyticsmodel.NetworkQualitySample
	for rows.Next() {
		var item analyticsmodel.NetworkQualitySample
		if err := rows.Scan(
			&item.ID,
			&item.NodeID,
			&item.NodeASN,
			&item.ClientASN,
			&item.ClientCountry,
			&item.ClientRegion,
			&item.IPFamily,
			&item.StatsVersion,
			&item.Source,
			&item.SampleCount,
			&item.RTTMinMs,
			&item.RTTP50Ms,
			&item.RTTP95Ms,
			&item.RTTHist,
			&item.PrefixSketch,
			&item.DistinctPrefixCount,
			&item.ClientLat,
			&item.ClientLon,
			&item.GeoAccuracyKm,
			&item.GeoSource,
			&item.RetransRate,
			&item.LossRate,
			&item.HopCount,
			&item.CapturedAt,
			&item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan network quality sample row: %w", err)
		}
		item.CapturedAt = item.CapturedAt.UTC()
		item.CreatedAt = item.CreatedAt.UTC()
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *clickhouseLogStore) ListDNSMetricSnapshots(ctx context.Context, instanceID string, since time.Time, limit int) ([]analyticsmodel.DNSMetricSnapshot, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	var parts []string
	var args []any
	if trimmed := strings.TrimSpace(instanceID); trimmed != "" {
		parts = append(parts, "instance_id = ?")
		args = append(args, trimmed)
	}
	if !since.IsZero() {
		parts = append(parts, "captured_at >= ?")
		args = append(args, since.UTC())
	}
	clause := "1"
	if len(parts) > 0 {
		clause = strings.Join(parts, " AND ")
	}
	sql := fmt.Sprintf(`
SELECT %s
FROM %s
WHERE %s
ORDER BY captured_at DESC, id DESC`, analyticsmodel.DNSMetricSnapshot{}.InsertColumns(), analyticsmodel.DNSMetricSnapshot{}.TableName(), clause)
	if limit > 0 {
		sql += clickHouseLimitClause
		args = append(args, limit)
	}
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list dns metric snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanDNSMetricSnapshotRows(rows)
}

func scanDNSMetricSnapshotRows(rows driver.Rows) ([]analyticsmodel.DNSMetricSnapshot, error) {
	var result []analyticsmodel.DNSMetricSnapshot
	for rows.Next() {
		var item analyticsmodel.DNSMetricSnapshot
		if err := rows.Scan(
			&item.ID,
			&item.InstanceID,
			&item.CapturedAt,
			&item.QueriesTotal,
			&item.QueriesSuccess,
			&item.QueriesNXDomain,
			&item.QueriesServFail,
			&item.QueriesRateLimited,
			&item.QPS,
			&item.LatencyP50Ms,
			&item.LatencyP95Ms,
			&item.LatencyP99Ms,
			&item.CacheHitRatio,
			&item.SnapshotVersion,
			&item.CPUUsagePercent,
			&item.MemoryUsagePercent,
			&item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan dns metric snapshot row: %w", err)
		}
		item.CapturedAt = item.CapturedAt.UTC()
		item.CreatedAt = item.CreatedAt.UTC()
		result = append(result, item)
	}
	return result, rows.Err()
}

// ListTrafficHourly reads the same 90-day authority as the per-host breakdown.
func (s *clickhouseLogStore) ListTrafficHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.NodeTrafficHourly, error) {
	return persistedNodeTraffic(ctx, s, nodeID, since)
}
func (s *clickhouseLogStore) ListAccessLogHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.AccessLogHourly, error) {
	return persistedAccessHours(ctx, s, nodeID, since)
}
