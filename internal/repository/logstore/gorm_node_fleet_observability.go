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
			"COUNT(*) FILTER (WHERE tcp_rtt_us > 0) AS tcp_rtt_count, " +
			"COALESCE(SUM(CASE WHEN origin_tcp_rtt_us > 0 THEN origin_tcp_rtt_us ELSE 0 END), 0) AS origin_tcp_rtt_us_sum, " +
			"COUNT(*) FILTER (WHERE origin_tcp_rtt_us > 0) AS origin_tcp_rtt_count",
	).Where("node_id <> ''")
	if err := q.Group("node_id, " + expr).Order("bucket_epoch ASC, node_id ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func newLatencyQuantiles() analyticsmodel.NodeAccessLogLatencyQuantiles {
	return analyticsmodel.NodeAccessLogLatencyQuantiles{
		ByBucket:          make(map[int64]float64),
		ByNode:            make(map[string]float64),
		EdgeRTTByBucket:   make(map[int64]float64),
		EdgeRTTByNode:     make(map[string]float64),
		OriginRTTByBucket: make(map[int64]float64),
		OriginRTTByNode:   make(map[string]float64),
	}
}

func (s *gormLogStore) LatencyQuantiles(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	result := newLatencyQuantiles()
	if bucketSeconds <= 0 {
		return result, fmt.Errorf("bucketSeconds must be positive")
	}
	if isPostgresDialect(s.db) {
		return s.latencyQuantilesPostgres(ctx, query, bucketSeconds)
	}
	return s.latencyQuantilesSQLite(ctx, query, bucketSeconds)
}

func (s *gormLogStore) queryPostgresMetricP95(
	ctx context.Context,
	f analyticsmodel.NodeAccessLogFilter,
	bucketExpr, column string,
	scale float64,
) (*float64, map[int64]float64, map[string]float64, error) {
	byBucket := make(map[int64]float64)
	byNode := make(map[string]float64)
	cond := fmt.Sprintf("node_id <> '' AND %s > 0", column)

	var overallRow struct {
		Cnt int64
		P95 *float64
	}
	qOverall := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).Where(cond)
	if err := qOverall.Select(fmt.Sprintf("COUNT(*) AS cnt, percentile_cont(0.95) WITHIN GROUP (ORDER BY %s) AS p95", column)).Scan(&overallRow).Error; err != nil {
		return nil, byBucket, byNode, err
	}
	if overallRow.Cnt == 0 {
		return nil, byBucket, byNode, nil
	}
	var overall *float64
	if overallRow.P95 != nil && !math.IsNaN(*overallRow.P95) && !math.IsInf(*overallRow.P95, 0) {
		v := *overallRow.P95 / scale
		overall = &v
	}

	var bucketRows []struct {
		BucketEpoch int64
		P95         float64
	}
	qBucket := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).Where(cond)
	if err := qBucket.Select(fmt.Sprintf("%s AS bucket_epoch, percentile_cont(0.95) WITHIN GROUP (ORDER BY %s) AS p95", bucketExpr, column)).
		Group(bucketExpr).Scan(&bucketRows).Error; err != nil {
		return nil, byBucket, byNode, err
	}
	for _, r := range bucketRows {
		if !math.IsNaN(r.P95) && !math.IsInf(r.P95, 0) {
			byBucket[r.BucketEpoch] = r.P95 / scale
		}
	}

	var nodeRows []struct {
		NodeID string
		P95    float64
	}
	qNode := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).Where(cond)
	if err := qNode.Select(fmt.Sprintf("node_id, percentile_cont(0.95) WITHIN GROUP (ORDER BY %s) AS p95", column)).
		Group("node_id").Scan(&nodeRows).Error; err != nil {
		return nil, byBucket, byNode, err
	}
	for _, r := range nodeRows {
		if !math.IsNaN(r.P95) && !math.IsInf(r.P95, 0) {
			byNode[r.NodeID] = r.P95 / scale
		}
	}
	return overall, byBucket, byNode, nil
}

func (s *gormLogStore) latencyQuantilesPostgres(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	result := newLatencyQuantiles()
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)

	var err error
	if result.Overall, result.ByBucket, result.ByNode, err = s.queryPostgresMetricP95(ctx, f, expr, "request_time_ms", 1.0); err != nil {
		return result, err
	}
	if result.EdgeRTTOverall, result.EdgeRTTByBucket, result.EdgeRTTByNode, err = s.queryPostgresMetricP95(ctx, f, expr, "tcp_rtt_us", microsecondsPerMilli); err != nil {
		return result, err
	}
	if result.OriginRTTOverall, result.OriginRTTByBucket, result.OriginRTTByNode, err = s.queryPostgresMetricP95(ctx, f, expr, "origin_tcp_rtt_us", microsecondsPerMilli); err != nil {
		return result, err
	}
	return result, nil
}

type quantileSeries struct {
	all      []float64
	byBucket map[int64][]float64
	byNode   map[string][]float64
}

func newQuantileSeries() *quantileSeries {
	return &quantileSeries{
		byBucket: make(map[int64][]float64),
		byNode:   make(map[string][]float64),
	}
}

func (qs *quantileSeries) add(nodeID string, bucketEpoch int64, value float64) {
	if value <= 0 {
		return
	}
	qs.all = append(qs.all, value)
	qs.byBucket[bucketEpoch] = append(qs.byBucket[bucketEpoch], value)
	qs.byNode[nodeID] = append(qs.byNode[nodeID], value)
}

func (qs *quantileSeries) finalize(byBucket map[int64]float64, byNode map[string]float64) *float64 {
	if len(qs.all) == 0 {
		return nil
	}
	overall := percentileCont95(qs.all)
	for epoch, vals := range qs.byBucket {
		byBucket[epoch] = percentileCont95(vals)
	}
	for nodeID, vals := range qs.byNode {
		byNode[nodeID] = percentileCont95(vals)
	}
	return &overall
}

func (s *gormLogStore) latencyQuantilesSQLite(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error) {
	result := newLatencyQuantiles()
	f := toNodeAccessLogFilter(query)
	expr := timeBucketSQL(s.db, "logged_at", bucketSeconds)
	var rows []struct {
		NodeID         string  `gorm:"column:node_id"`
		BucketEpoch    int64   `gorm:"column:bucket_epoch"`
		RequestTimeMs  float64 `gorm:"column:request_time_ms"`
		TCPRTTUs       float64 `gorm:"column:tcp_rtt_us"`
		OriginTCPRTTUs float64 `gorm:"column:origin_tcp_rtt_us"`
	}
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f).
		Where("node_id <> '' AND (request_time_ms > 0 OR tcp_rtt_us > 0 OR origin_tcp_rtt_us > 0)").
		Select("node_id, " + expr + " AS bucket_epoch, request_time_ms, tcp_rtt_us, origin_tcp_rtt_us").
		Order("logged_at DESC, id DESC").
		Limit(maxSQLiteQuantileRows)
	if err := q.Scan(&rows).Error; err != nil {
		return result, err
	}
	if len(rows) == 0 {
		return result, nil
	}
	reqSeries := newQuantileSeries()
	edgeSeries := newQuantileSeries()
	originSeries := newQuantileSeries()
	for _, r := range rows {
		reqSeries.add(r.NodeID, r.BucketEpoch, r.RequestTimeMs)
		edgeSeries.add(r.NodeID, r.BucketEpoch, r.TCPRTTUs/microsecondsPerMilli)
		originSeries.add(r.NodeID, r.BucketEpoch, r.OriginTCPRTTUs/microsecondsPerMilli)
	}
	result.Overall = reqSeries.finalize(result.ByBucket, result.ByNode)
	result.EdgeRTTOverall = edgeSeries.finalize(result.EdgeRTTByBucket, result.EdgeRTTByNode)
	result.OriginRTTOverall = originSeries.finalize(result.OriginRTTByBucket, result.OriginRTTByNode)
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
