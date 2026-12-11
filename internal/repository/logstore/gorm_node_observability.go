// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// InsertMetricSnapshot 写入入口：冻结检查 + 经 hook 入队（异步），不直接落库。
func (s *gormLogStore) InsertMetricSnapshot(ctx context.Context, record *model.OpenFlareMetricSnapshot) error {
	return enqueueObservability(ctx, s.ensureWritable, record, toAnalyticsNodeMetricSnapshot, func(h ObservabilityHooks) func(analyticsmodel.NodeMetricSnapshot) {
		return h.QueueMetricSnapshot
	})
}

func (s *gormLogStore) ListMetricSnapshots(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareMetricSnapshot, error) {
	var rows []analyticsmodel.NodeMetricSnapshot
	q := nodeIDScope(s.db.WithContext(ctx), nodeID).Where("captured_at >= ?", since).Order("captured_at DESC, id DESC")
	if err := q.Limit(limitOr(limit, migrationPageSize)).Find(&rows).Error; err != nil {
		return nil, err
	}
	return fromAnalyticsNodeMetricSnapshots(rows), nil
}

// ListLatestMetricSnapshots 按 node_id 返回窗口内最新一条指标快照。
func (s *gormLogStore) ListLatestMetricSnapshots(ctx context.Context, nodeID string, since time.Time) ([]*model.OpenFlareMetricSnapshot, error) {
	all, err := s.ListMetricSnapshots(ctx, nodeID, since, 0)
	if err != nil {
		return nil, err
	}
	latestByNode := make(map[string]*model.OpenFlareMetricSnapshot, len(all))
	for _, snapshot := range all {
		if snapshot == nil || snapshot.NodeID == "" {
			continue
		}
		if existing, ok := latestByNode[snapshot.NodeID]; ok && !snapshot.CapturedAt.After(existing.CapturedAt) {
			continue
		}
		latestByNode[snapshot.NodeID] = snapshot
	}
	result := make([]*model.OpenFlareMetricSnapshot, 0, len(latestByNode))
	for _, snapshot := range latestByNode {
		result = append(result, snapshot)
	}
	return result, nil
}

func (s *gormLogStore) ListLatestMetricSnapshotsByNodeIDs(ctx context.Context, nodeIDs []string, since time.Time) ([]*model.OpenFlareMetricSnapshot, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	conn := s.db.WithContext(ctx)
	ranked := conn.Model(&analyticsmodel.NodeMetricSnapshot{}).
		Select("*, ROW_NUMBER() OVER (PARTITION BY node_id ORDER BY captured_at DESC, id DESC) AS sample_rank").
		Where("node_id IN ? AND captured_at >= ?", nodeIDs, since.UTC())
	var rows []analyticsmodel.NodeMetricSnapshot
	if err := conn.Table("(?) AS ranked", ranked).Where("sample_rank = 1").Find(&rows).Error; err != nil {
		return nil, err
	}
	return fromAnalyticsNodeMetricSnapshots(rows), nil
}

func (s *gormLogStore) DeleteAllMetricSnapshots(ctx context.Context) (int64, error) {
	return gormDeleteAll(ctx, s, &analyticsmodel.NodeMetricSnapshot{})
}

func (s *gormLogStore) DeleteMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return gormDeleteBefore(ctx, s, &analyticsmodel.NodeMetricSnapshot{}, "captured_at < ?", cutoff)
}

// BatchInsertNodeMetricSnapshots 是 batchwriter flush 目标：GORM 分批落库。
func (s *gormLogStore) BatchInsertNodeMetricSnapshots(ctx context.Context, rows []analyticsmodel.NodeMetricSnapshot) error {
	return batchInsertAnalyticsRows(ctx, s, rows, func(row *analyticsmodel.NodeMetricSnapshot, _ time.Time) {
		if row.ID == 0 {
			row.ID = idgen.NextUint64ID()
		}
	})
}

// ListTrafficHourly 按小时从 of_node_access_logs 实时聚合，对齐 CH ListNodeTrafficHourly 口径：
// request_count=COUNT(*)、error_count=5xx、unique_visitor_count 恒 0（UV 需 raw uniqExact）。
func (s *gormLogStore) ListTrafficHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.NodeTrafficHourly, error) {
	expr := timeBucketSQL(s.db, "logged_at", hourBucketSeconds)
	type row struct {
		NodeID       string
		HourEpoch    int64
		RequestCount int64
		ErrorCount   int64
	}
	var rows []row
	q := nodeIDScope(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), strings.TrimSpace(nodeID))
	if !since.IsZero() {
		q = q.Where("logged_at >= ?", since.UTC())
	}
	q = q.Select(
		"node_id, " + expr + " AS hour_epoch, " +
			"COUNT(*) AS request_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 500) AS error_count",
	)
	if err := q.Group("node_id, " + expr).Order("hour_epoch ASC, node_id ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.NodeTrafficHourly, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.NodeTrafficHourly{
			NodeID:             r.NodeID,
			Hour:               time.Unix(r.HourEpoch, 0).UTC(),
			RequestCount:       r.RequestCount,
			ErrorCount:         r.ErrorCount,
			UniqueVisitorCount: 0,
		}
	}
	return out, nil
}

// ListAccessLogHourly 按 node/hour/host 从 of_node_access_logs 实时聚合，
// 对齐 CH of_access_log_hourly 字段（error_count=5xx、bytes_sent/request_length 求和）。
func (s *gormLogStore) ListAccessLogHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.AccessLogHourly, error) {
	expr := timeBucketSQL(s.db, "logged_at", hourBucketSeconds)
	type row struct {
		NodeID        string
		HourEpoch     int64
		Host          string
		RequestCount  int64
		ErrorCount    int64
		BytesSent     int64
		RequestLength int64
	}
	var rows []row
	q := nodeIDScope(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), strings.TrimSpace(nodeID))
	if !since.IsZero() {
		q = q.Where("logged_at >= ?", since.UTC())
	}
	q = q.Select(
		"node_id, " + expr + " AS hour_epoch, host, " +
			"COUNT(*) AS request_count, " +
			"COUNT(*) FILTER (WHERE status_code >= 500) AS error_count, " +
			"COALESCE(SUM(bytes_sent),0) AS bytes_sent, " +
			"COALESCE(SUM(request_length),0) AS request_length",
	)
	if err := q.Group("node_id, host, " + expr).Order("hour_epoch ASC, node_id ASC, host ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.AccessLogHourly, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.AccessLogHourly{
			NodeID:        r.NodeID,
			Hour:          time.Unix(r.HourEpoch, 0).UTC(),
			Host:          r.Host,
			RequestCount:  r.RequestCount,
			ErrorCount:    r.ErrorCount,
			BytesSent:     r.BytesSent,
			RequestLength: r.RequestLength,
		}
	}
	return out, nil
}

// ListMetricHourly 按小时从 of_node_metric_snapshots 实时聚合，口径对齐 CH raw 兜底
// listNodeMetricHourlyFromRaw：avg cpu/memory 用量、每节点相邻采样计数器增量
// （LAG 按 captured_at,id 排序；负增量按 0 丢弃）、reported_nodes=distinct node_id。
func (s *gormLogStore) ListMetricHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.NodeMetricHourly, error) {
	expr := timeBucketSQL(s.db, "captured_at", hourBucketSeconds)
	where := "1 = 1"
	var args []any
	if trimmed := strings.TrimSpace(nodeID); trimmed != "" {
		where += " AND node_id = ?"
		args = append(args, trimmed)
	}
	if !since.IsZero() {
		where += " AND captured_at >= ?"
		args = append(args, since.UTC())
	}
	counterDelta := func(col string) string {
		lag := "LAG(" + col + ", 1, " + col + ") OVER (PARTITION BY node_id ORDER BY captured_at, id)"
		return "CASE WHEN " + col + " - " + lag + " < 0 THEN 0 ELSE " + col + " - " + lag + " END"
	}
	sql := `
SELECT hour_epoch,
	AVG(cpu_usage_percent) AS average_cpu_usage_percent,
	COALESCE(AVG(memory_usage_percent), 0) AS average_memory_usage_percent,
	SUM(rx_delta) AS network_rx_bytes,
	SUM(tx_delta) AS network_tx_bytes,
	SUM(read_delta) AS disk_read_bytes,
	SUM(write_delta) AS disk_write_bytes,
	COUNT(DISTINCT node_id) AS reported_nodes
FROM (
	SELECT node_id, ` + expr + ` AS hour_epoch,
		cpu AS cpu_usage_percent,
		CASE WHEN ram_total > 0 THEN (ram * 100.0) / ram_total END AS memory_usage_percent,
		` + counterDelta("net_total_down") + ` AS rx_delta,
		` + counterDelta("net_total_up") + ` AS tx_delta,
		` + counterDelta("disk_read_bytes") + ` AS read_delta,
		` + counterDelta("disk_write_bytes") + ` AS write_delta
	FROM of_node_metric_snapshots
	WHERE ` + where + `
) AS deltas
GROUP BY hour_epoch
ORDER BY hour_epoch ASC`
	type row struct {
		HourEpoch                 int64
		AverageCPUUsagePercent    float64
		AverageMemoryUsagePercent float64
		NetworkRxBytes            int64
		NetworkTxBytes            int64
		DiskReadBytes             int64
		DiskWriteBytes            int64
		ReportedNodes             int64
	}
	var rows []row
	if err := s.db.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.NodeMetricHourly, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.NodeMetricHourly{
			Hour:                      time.Unix(r.HourEpoch, 0).UTC(),
			AverageCPUUsagePercent:    r.AverageCPUUsagePercent,
			AverageMemoryUsagePercent: r.AverageMemoryUsagePercent,
			NetworkRxBytes:            r.NetworkRxBytes,
			NetworkTxBytes:            r.NetworkTxBytes,
			DiskReadBytes:             r.DiskReadBytes,
			DiskWriteBytes:            r.DiskWriteBytes,
			ReportedNodes:             int(r.ReportedNodes),
		}
	}
	return out, nil
}

// ListMetricSnapshotsForMigration 按 id 升序分页读取（迁移复制用）。
func (s *gormLogStore) ListMetricSnapshotsForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NodeMetricSnapshot, error) {
	return gormListForMigration[analyticsmodel.NodeMetricSnapshot](ctx, s.db, afterID, limit)
}

// InsertPingRecord 写入入口：冻结检查 + 经 hook 入队（异步），不直接落库。
func (s *gormLogStore) InsertPingRecord(ctx context.Context, record *model.OpenFlarePingRecord) error {
	return enqueueObservability(ctx, s.ensureWritable, record, toAnalyticsNodePingRecord, func(h ObservabilityHooks) func(analyticsmodel.NodePingRecord) {
		return h.QueuePingRecord
	})
}

func (s *gormLogStore) ListPingRecords(ctx context.Context, nodeID string, taskID uint, since time.Time, limit int) ([]*model.OpenFlarePingRecord, error) {
	var rows []analyticsmodel.NodePingRecord
	q := nodeIDScope(s.db.WithContext(ctx).Model(&analyticsmodel.NodePingRecord{}), strings.TrimSpace(nodeID))
	if taskID > 0 {
		q = q.Where("task_id = ?", uint64(taskID))
	}
	if !since.IsZero() {
		q = q.Where("recorded_at >= ?", since.UTC())
	}
	q = q.Order("recorded_at DESC, id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return fromAnalyticsNodePingRecords(rows), nil
}

func (s *gormLogStore) ListRecentPingRecordsByTask(ctx context.Context, tasks map[uint]analyticsmodel.PingTaskWindow, limit int) ([]*model.OpenFlarePingRecord, error) {
	clause, args := pingTaskNodesFilter(tasks)
	if clause == "" || limit <= 0 {
		return nil, nil
	}
	conn := s.db.WithContext(ctx)
	ranked := conn.Model(&analyticsmodel.NodePingRecord{}).
		Select("*, ROW_NUMBER() OVER (PARTITION BY node_id, task_id ORDER BY recorded_at DESC, id DESC) AS sample_rank").
		Where(clause, args...)
	var rows []analyticsmodel.NodePingRecord
	if err := conn.Table("(?) AS ranked", ranked).Where("sample_rank <= ?", limit).
		Order("recorded_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return fromAnalyticsNodePingRecords(rows), nil
}

func (s *gormLogStore) DeleteAllPingRecords(ctx context.Context) (int64, error) {
	return gormDeleteAll(ctx, s, &analyticsmodel.NodePingRecord{})
}

func (s *gormLogStore) DeletePingRecordsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return gormDeleteBefore(ctx, s, &analyticsmodel.NodePingRecord{}, "recorded_at < ?", cutoff.UTC())
}

func (s *gormLogStore) DeletePingRecordsByTaskIDs(ctx context.Context, taskIDs []uint) (int64, error) {
	if len(taskIDs) == 0 {
		return 0, nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	res := s.db.WithContext(ctx).Where("task_id IN ?", taskIDs).Delete(&analyticsmodel.NodePingRecord{})
	return res.RowsAffected, res.Error
}

// BatchInsertNodePingRecords 是 batchwriter flush 目标：GORM 分批落库。
func (s *gormLogStore) BatchInsertNodePingRecords(ctx context.Context, rows []analyticsmodel.NodePingRecord) error {
	return batchInsertAnalyticsRows(ctx, s, rows, func(row *analyticsmodel.NodePingRecord, now time.Time) {
		if row.ID == 0 {
			row.ID = idgen.NextUint64ID()
		}
		if row.RecordedAt.IsZero() {
			row.RecordedAt = now
		}
		if row.CreatedAt.IsZero() {
			row.CreatedAt = now
		}
	})
}

// ListPingRecordsForMigration 按 id 升序分页读取（迁移复制用）。
func (s *gormLogStore) ListPingRecordsForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NodePingRecord, error) {
	return gormListForMigration[analyticsmodel.NodePingRecord](ctx, s.db, afterID, limit)
}

// InsertNetworkQualitySample 写入入口：冻结检查 + 经 hook 入队（异步），不直接落库。
func (s *gormLogStore) InsertNetworkQualitySample(ctx context.Context, record *model.OpenFlareNetworkQualitySample) error {
	return enqueueObservability(ctx, s.ensureWritable, record, toAnalyticsNetworkQualitySample, func(h ObservabilityHooks) func(analyticsmodel.NetworkQualitySample) {
		return h.QueueNetworkQualitySample
	})
}

// BatchInsertNetworkQualitySamples 是 batchwriter flush 目标：GORM 分批落库。
func (s *gormLogStore) BatchInsertNetworkQualitySamples(ctx context.Context, rows []analyticsmodel.NetworkQualitySample) error {
	return batchInsertAnalyticsRows(ctx, s, rows, func(row *analyticsmodel.NetworkQualitySample, now time.Time) {
		if row.ID == 0 {
			row.ID = idgen.NextUint64ID()
		}
		if row.CapturedAt.IsZero() {
			row.CapturedAt = now
		}
		if row.CreatedAt.IsZero() {
			row.CreatedAt = now
		}
	})
}

func (s *gormLogStore) ListNetworkQualitySamplesSince(ctx context.Context, since time.Time, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	return s.ListNetworkQualitySamplesPage(ctx, since, nil, 0, limit)
}

func (s *gormLogStore) ListNetworkQualitySamplesPage(ctx context.Context, since time.Time, beforeTime *time.Time, beforeID uint64, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	var rows []analyticsmodel.NetworkQualitySample
	q := s.db.WithContext(ctx).Model(&analyticsmodel.NetworkQualitySample{})
	if !since.IsZero() {
		q = q.Where("captured_at >= ?", since.UTC())
	}
	if beforeTime != nil && !beforeTime.IsZero() {
		ts := beforeTime.UTC()
		q = q.Where("(captured_at < ? OR (captured_at = ? AND id < ?))", ts, ts, beforeID)
	}
	q = q.Order("captured_at DESC, id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *gormLogStore) ListNetworkQualitySamplesForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	return gormListForMigration[analyticsmodel.NetworkQualitySample](ctx, s.db, afterID, limit)
}

func (s *gormLogStore) DeleteAllNetworkQualitySamples(ctx context.Context) (int64, error) {
	return gormDeleteAll(ctx, s, &analyticsmodel.NetworkQualitySample{})
}

func (s *gormLogStore) DeleteNetworkQualitySamplesBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return gormDeleteBefore(ctx, s, &analyticsmodel.NetworkQualitySample{}, "captured_at < ?", cutoff.UTC())
}

// InsertDNSMetricSnapshot 写入入口：冻结检查 + 经 hook 入队（异步），不直接落库。
func (s *gormLogStore) InsertDNSMetricSnapshot(ctx context.Context, record *model.OpenFlareDNSMetricSnapshot) error {
	return enqueueObservability(ctx, s.ensureWritable, record, toAnalyticsDNSMetricSnapshot, func(h ObservabilityHooks) func(analyticsmodel.DNSMetricSnapshot) {
		return h.QueueDNSMetricSnapshot
	})
}

// BatchInsertDNSMetricSnapshots 是 batchwriter flush 目标：GORM 分批落库。
func (s *gormLogStore) BatchInsertDNSMetricSnapshots(ctx context.Context, rows []analyticsmodel.DNSMetricSnapshot) error {
	return batchInsertAnalyticsRows(ctx, s, rows, func(row *analyticsmodel.DNSMetricSnapshot, now time.Time) {
		if row.ID == 0 {
			row.ID = idgen.NextUint64ID()
		}
		if row.CapturedAt.IsZero() {
			row.CapturedAt = now
		}
		if row.CreatedAt.IsZero() {
			row.CreatedAt = now
		}
	})
}

func (s *gormLogStore) ListDNSMetricSnapshots(ctx context.Context, instanceID string, since time.Time, limit int) ([]analyticsmodel.DNSMetricSnapshot, error) {
	var rows []analyticsmodel.DNSMetricSnapshot
	q := s.db.WithContext(ctx).Model(&analyticsmodel.DNSMetricSnapshot{})
	if trimmed := strings.TrimSpace(instanceID); trimmed != "" {
		q = q.Where("instance_id = ?", trimmed)
	}
	if !since.IsZero() {
		q = q.Where("captured_at >= ?", since.UTC())
	}
	q = q.Order("captured_at DESC, id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *gormLogStore) ListDNSMetricSnapshotsForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.DNSMetricSnapshot, error) {
	return gormListForMigration[analyticsmodel.DNSMetricSnapshot](ctx, s.db, afterID, limit)
}

func (s *gormLogStore) DeleteAllDNSMetricSnapshots(ctx context.Context) (int64, error) {
	return gormDeleteAll(ctx, s, &analyticsmodel.DNSMetricSnapshot{})
}

func (s *gormLogStore) DeleteDNSMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return gormDeleteBefore(ctx, s, &analyticsmodel.DNSMetricSnapshot{}, "captured_at < ?", cutoff.UTC())
}
