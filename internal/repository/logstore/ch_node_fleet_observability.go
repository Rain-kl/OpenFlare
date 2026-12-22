// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) NodePerformanceBuckets(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogPerformanceBucket, error) {
	if bucketSeconds <= 0 {
		return nil, fmt.Errorf("bucketSeconds must be positive")
	}
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	clause, args := buildCHNodeAccessLogFilterClause(toNodeAccessLogFilter(query))
	bucketExpr := chNodeAccessLogBucketEpochExpr(bucketSeconds)
	sql := fmt.Sprintf(`
SELECT
	node_id,
	%s AS bucket_epoch,
	count() AS request_count,
	countIf(status_code >= 400 AND status_code < 500) AS status_4xx_count,
	countIf(status_code >= 500) AS status_5xx_count,
	sumIf(toFloat64(request_time_ms), request_time_ms > 0) AS latency_sum_ms,
	countIf(request_time_ms > 0) AS latency_count,
	sumIf(toFloat64(tcp_rtt_us), tcp_rtt_us > 0) AS tcp_rtt_us_sum,
	countIf(tcp_rtt_us > 0) AS tcp_rtt_count,
	sumIf(toFloat64(origin_tcp_rtt_us), origin_tcp_rtt_us > 0) AS origin_tcp_rtt_us_sum,
	countIf(origin_tcp_rtt_us > 0) AS origin_tcp_rtt_count
FROM %s
WHERE %s AND node_id != ''
GROUP BY node_id, bucket_epoch
ORDER BY bucket_epoch ASC, node_id ASC`, bucketExpr, analyticsmodel.NodeAccessLog{}.TableName(), clause)
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("node performance buckets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []analyticsmodel.NodeAccessLogPerformanceBucket
	for rows.Next() {
		var (
			nodeID                                                                                     string
			bucketEpoch                                                                                int64
			requestCount, status4xxCount, status5xxCount, latencyCount, tcpRTTCount, originTCPRTTCount uint64
			latencySumMs, tcpRTTUsSum, originTCPRTTUsSum                                               float64
		)
		if err := rows.Scan(&nodeID, &bucketEpoch, &requestCount, &status4xxCount, &status5xxCount, &latencySumMs, &latencyCount, &tcpRTTUsSum, &tcpRTTCount, &originTCPRTTUsSum, &originTCPRTTCount); err != nil {
			return nil, fmt.Errorf("scan node performance bucket: %w", err)
		}
		out = append(out, analyticsmodel.NodeAccessLogPerformanceBucket{
			NodeID:            nodeID,
			BucketEpoch:       bucketEpoch,
			RequestCount:      safeInt64Count(requestCount),
			Status4xxCount:    safeInt64Count(status4xxCount),
			Status5xxCount:    safeInt64Count(status5xxCount),
			LatencySumMs:      latencySumMs,
			LatencyCount:      safeInt64Count(latencyCount),
			TCPRTTUsSum:       tcpRTTUsSum,
			TCPRTTCount:       safeInt64Count(tcpRTTCount),
			OriginTCPRTTUsSum: originTCPRTTUsSum,
			OriginTCPRTTCount: safeInt64Count(originTCPRTTCount),
		})
	}
	return out, rows.Err()
}

func queryCHMetricP95(
	ctx context.Context,
	conn driver.Conn,
	table, clause string,
	args []any,
	bucketExpr, column string,
	scale float64,
) (*float64, map[int64]float64, map[string]float64, error) {
	byBucket := make(map[int64]float64)
	byNode := make(map[string]float64)
	where := combineCHNodeAccessLogSQLClauses(clause, fmt.Sprintf("node_id != '' AND %s > 0", column))

	var overallCnt uint64
	var overallP95 float64
	overallSQL := fmt.Sprintf(`
SELECT count(), if(count() > 0, quantileTDigest(0.95)(toFloat64(%s)), 0.0)
FROM %s
WHERE %s`, column, table, where)
	if err := conn.QueryRow(ctx, overallSQL, args...).Scan(&overallCnt, &overallP95); err != nil {
		return nil, byBucket, byNode, fmt.Errorf("latency quantiles overall (%s): %w", column, err)
	}
	if overallCnt == 0 {
		return nil, byBucket, byNode, nil
	}
	var overall *float64
	if !math.IsNaN(overallP95) && !math.IsInf(overallP95, 0) {
		v := overallP95 / scale
		overall = &v
	}

	bucketSQL := fmt.Sprintf(`
SELECT %s AS bucket_epoch, quantileTDigest(0.95)(toFloat64(%s)) AS p95
FROM %s
WHERE %s
GROUP BY bucket_epoch`, bucketExpr, column, table, where)
	bRows, err := conn.Query(ctx, bucketSQL, args...)
	if err != nil {
		return nil, byBucket, byNode, fmt.Errorf("latency quantiles by bucket (%s): %w", column, err)
	}
	defer func() { _ = bRows.Close() }()
	for bRows.Next() {
		var epoch int64
		var p95 float64
		if err := bRows.Scan(&epoch, &p95); err != nil {
			return nil, byBucket, byNode, fmt.Errorf("scan latency quantile bucket (%s): %w", column, err)
		}
		if !math.IsNaN(p95) && !math.IsInf(p95, 0) {
			byBucket[epoch] = p95 / scale
		}
	}
	if err := bRows.Err(); err != nil {
		return nil, byBucket, byNode, err
	}

	nodeSQL := fmt.Sprintf(`
SELECT node_id, quantileTDigest(0.95)(toFloat64(%s)) AS p95
FROM %s
WHERE %s
GROUP BY node_id`, column, table, where)
	nRows, err := conn.Query(ctx, nodeSQL, args...)
	if err != nil {
		return nil, byBucket, byNode, fmt.Errorf("latency quantiles by node (%s): %w", column, err)
	}
	defer func() { _ = nRows.Close() }()
	for nRows.Next() {
		var nodeID string
		var p95 float64
		if err := nRows.Scan(&nodeID, &p95); err != nil {
			return nil, byBucket, byNode, fmt.Errorf("scan latency quantile node (%s): %w", column, err)
		}
		if !math.IsNaN(p95) && !math.IsInf(p95, 0) {
			byNode[nodeID] = p95 / scale
		}
	}
	return overall, byBucket, byNode, nRows.Err()
}

func (s *clickhouseLogStore) LatencyQuantiles(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	result := newLatencyQuantiles()
	if bucketSeconds <= 0 {
		return result, fmt.Errorf("bucketSeconds must be positive")
	}
	conn, err := chConn()
	if err != nil {
		return result, err
	}
	clause, args := buildCHNodeAccessLogFilterClause(toNodeAccessLogFilter(query))
	table := analyticsmodel.NodeAccessLog{}.TableName()
	bucketExpr := chNodeAccessLogBucketEpochExpr(bucketSeconds)

	if result.Overall, result.ByBucket, result.ByNode, err = queryCHMetricP95(ctx, conn, table, clause, args, bucketExpr, "request_time_ms", 1.0); err != nil {
		return result, err
	}
	if result.EdgeRTTOverall, result.EdgeRTTByBucket, result.EdgeRTTByNode, err = queryCHMetricP95(ctx, conn, table, clause, args, bucketExpr, "tcp_rtt_us", microsecondsPerMilli); err != nil {
		return result, err
	}
	if result.OriginRTTOverall, result.OriginRTTByBucket, result.OriginRTTByNode, err = queryCHMetricP95(ctx, conn, table, clause, args, bucketExpr, "origin_tcp_rtt_us", microsecondsPerMilli); err != nil {
		return result, err
	}
	return result, nil
}

func (s *clickhouseLogStore) NodeMetricBuckets(ctx context.Context, nodeIDs []string, since, until time.Time, bucketSeconds int64) ([]analyticsmodel.NodeMetricPerformanceBucket, error) {
	if len(nodeIDs) == 0 || bucketSeconds <= 0 {
		return nil, nil
	}
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	const timeBoundArgsCount = 2
	placeholders := make([]string, len(nodeIDs))
	args := make([]any, 0, len(nodeIDs)+timeBoundArgsCount)
	for i, id := range nodeIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	parts := []string{"node_id IN (" + strings.Join(placeholders, ", ") + ")"}
	if !since.IsZero() {
		parts = append(parts, "captured_at >= ?")
		args = append(args, since.UTC())
	}
	if !until.IsZero() {
		parts = append(parts, "captured_at <= ?")
		args = append(args, until.UTC())
	}
	bucketExpr := fmt.Sprintf("toInt64(intDiv(toUnixTimestamp(captured_at), %d) * %d)", bucketSeconds, bucketSeconds)
	sql := fmt.Sprintf(`
SELECT
	node_id,
	%s AS bucket_epoch,
	count() AS sample_count,
	sum(toFloat64(cpu)) AS cpu_sum,
	count() AS cpu_count,
	sumIf(toFloat64(ram) * 100.0 / toFloat64(ram_total), ram_total > 0) AS memory_ratio_sum,
	countIf(ram_total > 0) AS memory_ratio_count,
	sumIf(toFloat64(disk) * 100.0 / toFloat64(disk_total), disk_total > 0) AS storage_ratio_sum,
	countIf(disk_total > 0) AS storage_ratio_count
FROM %s
WHERE %s
GROUP BY node_id, bucket_epoch
ORDER BY bucket_epoch ASC, node_id ASC`, bucketExpr, analyticsmodel.NodeMetricSnapshot{}.TableName(), strings.Join(parts, " AND "))
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("node metric buckets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []analyticsmodel.NodeMetricPerformanceBucket
	for rows.Next() {
		var (
			nodeID                                        string
			bucketEpoch                                   int64
			sampleCount, cpuCount, memCount, storageCount uint64
			cpuSum, memoryRatioSum, storageRatioSum       float64
		)
		if err := rows.Scan(&nodeID, &bucketEpoch, &sampleCount, &cpuSum, &cpuCount, &memoryRatioSum, &memCount, &storageRatioSum, &storageCount); err != nil {
			return nil, fmt.Errorf("scan node metric bucket: %w", err)
		}
		out = append(out, analyticsmodel.NodeMetricPerformanceBucket{
			NodeID:            nodeID,
			BucketEpoch:       bucketEpoch,
			SampleCount:       safeInt64Count(sampleCount),
			CPUSum:            cpuSum,
			CPUCount:          safeInt64Count(cpuCount),
			MemoryRatioSum:    memoryRatioSum,
			MemoryRatioCount:  safeInt64Count(memCount),
			StorageRatioSum:   storageRatioSum,
			StorageRatioCount: safeInt64Count(storageCount),
		})
	}
	return out, rows.Err()
}
