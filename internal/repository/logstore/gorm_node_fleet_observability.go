// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

const maxSQLiteQuantileRows = 20000

func (s *gormLogStore) NodePerformanceBuckets(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogPerformanceBucket, error) {
	if bucketSeconds <= 0 {
		return nil, fmt.Errorf("bucketSeconds must be positive")
	}
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	var rows []analyticsmodel.NodeAccessLogPerformanceBucket
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Select(
		"node_id, " +
			expr + " AS bucket_epoch, " +
			"COUNT(*) AS request_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 400 AND status_code < 500) AS status_4xx_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 500) AS status_5xx_count, " +
			"COALESCE(SUM(CASE WHEN request_time_ms > 0 THEN request_time_ms ELSE 0 END), 0) AS latency_sum_ms, " +
			"COUNT(*) FILTER (WHERE request_time_ms > 0) AS latency_count, " +
			"COALESCE(SUM(CASE WHEN tcp_rtt_us > 0 THEN tcp_rtt_us ELSE 0 END), 0) AS tcp_rtt_us_sum, " +
			"COUNT(*) FILTER (WHERE tcp_rtt_us > 0) AS tcp_rtt_count",
	).Where("node_id <> ''")
	if err := q.Group("node_id, " + expr).Order("bucket_epoch ASC, node_id ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *gormLogStore) LatencyQuantiles(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	result := analyticsmodel.NodeAccessLogLatencyQuantiles{
		ByBucket: make(map[int64]float64),
		ByNode:   make(map[string]float64),
	}
	if bucketSeconds <= 0 {
		return result, fmt.Errorf("bucketSeconds must be positive")
	}
	if isPostgresDialect(s.db) {
		return s.latencyQuantilesPostgres(ctx, query, bucketSeconds)
	}
	return s.latencyQuantilesSQLite(ctx, query, bucketSeconds)
}

func (s *gormLogStore) latencyQuantilesPostgres(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	result := analyticsmodel.NodeAccessLogLatencyQuantiles{
		ByBucket: make(map[int64]float64),
		ByNode:   make(map[string]float64),
	}
	f := toNodeAccessLogFilter(query)
	qOverall := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).
		Where("node_id <> '' AND request_time_ms > 0")
	var overallRow struct {
		Cnt int64
		P95 *float64
	}
	if err := qOverall.Select("COUNT(*) AS cnt, percentile_cont(0.95) WITHIN GROUP (ORDER BY request_time_ms) AS p95").Scan(&overallRow).Error; err != nil {
		return result, err
	}
	if overallRow.Cnt == 0 {
		return result, nil
	}
	if overallRow.P95 != nil && !math.IsNaN(*overallRow.P95) {
		v := *overallRow.P95
		result.Overall = &v
	}

	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	var bucketRows []struct {
		BucketEpoch int64
		P95         float64
	}
	qBucket := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).
		Where("node_id <> '' AND request_time_ms > 0")
	if err := qBucket.Select(expr + " AS bucket_epoch, percentile_cont(0.95) WITHIN GROUP (ORDER BY request_time_ms) AS p95").
		Group(expr).Scan(&bucketRows).Error; err != nil {
		return result, err
	}
	for _, r := range bucketRows {
		if !math.IsNaN(r.P95) && !math.IsInf(r.P95, 0) {
			result.ByBucket[r.BucketEpoch] = r.P95
		}
	}

	var nodeRows []struct {
		NodeID string
		P95    float64
	}
	qNode := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).
		Where("node_id <> '' AND request_time_ms > 0")
	if err := qNode.Select("node_id, percentile_cont(0.95) WITHIN GROUP (ORDER BY request_time_ms) AS p95").
		Group("node_id").Scan(&nodeRows).Error; err != nil {
		return result, err
	}
	for _, r := range nodeRows {
		if !math.IsNaN(r.P95) && !math.IsInf(r.P95, 0) {
			result.ByNode[r.NodeID] = r.P95
		}
	}
	return result, nil
}

func (s *gormLogStore) latencyQuantilesSQLite(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	result := analyticsmodel.NodeAccessLogLatencyQuantiles{
		ByBucket: make(map[int64]float64),
		ByNode:   make(map[string]float64),
	}
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	var rows []struct {
		NodeID        string
		BucketEpoch   int64
		RequestTimeMs float64
	}
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).
		Where("node_id <> '' AND request_time_ms > 0").
		Select("node_id, " + expr + " AS bucket_epoch, request_time_ms").
		Order("logged_at DESC, id DESC").
		Limit(maxSQLiteQuantileRows)
	if err := q.Scan(&rows).Error; err != nil {
		return result, err
	}
	if len(rows) == 0 {
		return result, nil
	}
	all := make([]float64, 0, len(rows))
	byBucket := make(map[int64][]float64)
	byNode := make(map[string][]float64)
	for _, r := range rows {
		all = append(all, r.RequestTimeMs)
		byBucket[r.BucketEpoch] = append(byBucket[r.BucketEpoch], r.RequestTimeMs)
		byNode[r.NodeID] = append(byNode[r.NodeID], r.RequestTimeMs)
	}
	overall := percentileCont95(all)
	result.Overall = &overall
	for epoch, vals := range byBucket {
		result.ByBucket[epoch] = percentileCont95(vals)
	}
	for nodeID, vals := range byNode {
		result.ByNode[nodeID] = percentileCont95(vals)
	}
	return result, nil
}

// percentileCont95 mirrors PostgreSQL percentile_cont(0.95) using linear interpolation.
func percentileCont95(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	if len(values) == 1 {
		return values[0]
	}
	pos := 0.95 * float64(len(values)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return values[lo]
	}
	frac := pos - float64(lo)
	return values[lo] + frac*(values[hi]-values[lo])
}

func (s *gormLogStore) NodeMetricBuckets(ctx context.Context, nodeIDs []string, since, until time.Time, bucketSeconds int64) ([]analyticsmodel.NodeMetricPerformanceBucket, error) {
	if len(nodeIDs) == 0 || bucketSeconds <= 0 {
		return nil, nil
	}
	expr := timeBucketSQL(s.db, "captured_at", bucketSeconds)
	q := s.db.WithContext(ctx).Model(&analyticsmodel.NodeMetricSnapshot{}).
		Where("node_id IN ?", nodeIDs)
	if !since.IsZero() {
		q = q.Where("captured_at >= ?", since.UTC())
	}
	if !until.IsZero() {
		q = q.Where("captured_at <= ?", until.UTC())
	}
	var rows []analyticsmodel.NodeMetricPerformanceBucket
	err := q.Select(
		"node_id, " +
			expr + " AS bucket_epoch, " +
			"COUNT(*) AS sample_count, " +
			"COALESCE(SUM(cpu), 0) AS cpu_sum, " +
			"COUNT(*) AS cpu_count, " +
			"COALESCE(SUM(CASE WHEN ram_total > 0 THEN (100.0 * ram) / ram_total ELSE 0 END), 0) AS memory_ratio_sum, " +
			"COUNT(*) FILTER (WHERE ram_total > 0) AS memory_ratio_count, " +
			"COALESCE(SUM(CASE WHEN disk_total > 0 THEN (100.0 * disk) / disk_total ELSE 0 END), 0) AS storage_ratio_sum, " +
			"COUNT(*) FILTER (WHERE disk_total > 0) AS storage_ratio_count",
	).Group("node_id, " + expr).Order("bucket_epoch ASC, node_id ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}
