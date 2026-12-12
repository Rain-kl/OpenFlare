// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// InsertMetricSnapshot 写入入口：冻结检查 + 经 hook 入队（异步），不直接落库。
func (s *gormLogStore) InsertMetricSnapshot(ctx context.Context, record *model.OpenFlareMetricSnapshot) error {
	return enqueueObservability(ctx, s.ensureWritable, record, toAnalyticsNodeMetricSnapshot, func(h ObservabilityHooks) func(analyticsmodel.NodeMetricSnapshot) {
		return h.QueueMetricSnapshot
	})
}

func (s *gormLogStore) ListMetricSnapshots(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareMetricSnapshot, error) {
	var rows []analyticsmodel.NodeMetricSnapshot
	q := nodeIDScope(s.db.WithContext(ctx), nodeID).Where("captured_at >= ?", since.UTC()).Order("captured_at DESC, id DESC")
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
	return gormDeleteBefore(ctx, s, &analyticsmodel.NodeMetricSnapshot{}, "captured_at < ?", cutoff.UTC())
}

// BatchInsertNodeMetricSnapshots 是 batchwriter flush 目标：GORM 分批落库。
func (s *gormLogStore) BatchInsertNodeMetricSnapshots(ctx context.Context, rows []analyticsmodel.NodeMetricSnapshot) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	for i := range rows {
		rows[i].CapturedAt = rows[i].CapturedAt.UTC()
		if rows[i].ID == 0 {
			rows[i].CapacityNaturalIdentity = true
			rows[i].ID = idgen.NextUint64ID()
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for batch := range slices.Chunk(rows, insertBatchSize) {
			// Keep the original keys if the driver fills INSERT ... RETURNING into the destination.
			incoming := slices.Clone(batch)
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&incoming)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == int64(len(batch)) {
				continue
			}
			// Only a duplicate incurs a read. A different immutable payload sharing a primary
			// key rolls back the entire flush, including any new members of a mixed batch.
			ids := make([]uint64, 0, len(batch))
			for _, r := range batch {
				ids = append(ids, r.ID)
			}
			var found []analyticsmodel.NodeMetricSnapshot
			if err := tx.Where("id IN ?", ids).Find(&found).Error; err != nil {
				return err
			}
			byID := make(map[uint64]analyticsmodel.NodeMetricSnapshot, len(found))
			canonical := func(r analyticsmodel.NodeMetricSnapshot) analyticsmodel.NodeMetricSnapshot {
				r.CreatedAt = time.Time{}
				r.CapturedAt = r.CapturedAt.UTC()
				if tx.Name() == "postgres" {
					r.CapturedAt = r.CapturedAt.Truncate(time.Microsecond)
				}
				return r
			}
			for _, r := range found {
				byID[r.ID] = canonical(r)
			}
			for _, r := range batch {
				old, ok := byID[r.ID]
				if !ok || old != canonical(r) {
					return errors.New("conflicting immutable node metric snapshot")
				}
			}
		}
		return projectCapacitySamples(tx, rows)
	})
}

const portableBindLimit = 999 // SQLite before 3.32
const capacitySampleBindings = 10

// Keep the projection atomic with the detail batch, without database triggers.
// Replays must not reset the revision of an already published sample.
func projectCapacitySamples(tx *gorm.DB, rows []analyticsmodel.NodeMetricSnapshot) error {
	var floor int64
	if err := tx.Raw("SELECT " + capacityFloorSQL).Row().Scan(&floor); err != nil {
		return err
	}
	for batch := range slices.Chunk(rows, portableBindLimit/capacitySampleBindings) {
		args := make([]any, 0, len(batch)*capacitySampleBindings)
		for _, r := range batch {
			if r.CapturedAt.Unix() < floor {
				continue
			}
			id := r.ID
			if r.CapacityNaturalIdentity {
				id = 0
			}
			args = append(args, r.NodeID, r.CapturedAt.UnixMilli(), id, r.CPUUsagePercent, r.MemoryUsedBytes, r.MemoryTotalBytes, r.NetworkRxBytes, r.NetworkTxBytes, r.DiskReadBytes, r.DiskWriteBytes)
		}
		if len(args) == 0 {
			continue
		}
		q := "INSERT INTO of_node_capacity_samples (" + pendingCapacitySignature + ") VALUES " + strings.TrimSuffix(strings.Repeat("(?,?,?,?,?,?,?,?,?,?),", len(args)/capacitySampleBindings), ",") + " ON CONFLICT DO NOTHING"
		if err := tx.Exec(q, args...).Error; err != nil {
			return err
		}
	}
	return nil
}

// ListTrafficHourly reads the same 90-day authority as the per-host breakdown.
func (s *gormLogStore) ListTrafficHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.NodeTrafficHourly, error) {
	return persistedNodeTraffic(ctx, s, nodeID, since)
}
func (s *gormLogStore) ListAccessLogHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.AccessLogHourly, error) {
	return persistedAccessHours(ctx, s, nodeID, since)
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
