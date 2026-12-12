// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *gormLogStore) CheckAccessLogExport(ctx context.Context, _ time.Time) error {
	if err := s.checkAccessExport(ctx, analyticsmodel.NodeAccessLog{}.TableName(), "access", "logged_at", "created_at"); err != nil {
		return err
	}
	return validateEventExport(func(q string) (int64, error) {
		var n int64
		err := s.db.WithContext(ctx).Raw(q).Scan(&n).Error
		return n, err
	})
}

// InsertBatch 节点访问日志写入入口：冻结检查后经 hook 入队（异步），与现状一致。
func (s *gormLogStore) InsertBatch(ctx context.Context, records []*model.OpenFlareAccessLog) error {
	return enqueueNodeAccessLogs(ctx, s.ensureWritable, records)
}

// BatchInsertNodeAccessLogs 是 batchwriter flush 目标：GORM 分批落库。
func (s *gormLogStore) BatchInsertNodeAccessLogs(ctx context.Context, rows []analyticsmodel.NodeAccessLog) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	now := time.Now().UTC()
	for i := range rows {
		r := &rows[i]
		if r.ID == 0 {
			r.ID = idgen.NextUint64ID()
		}
		r.LoggedAt = logTimestamp(r.LoggedAt)
		if r.CreatedAt.IsZero() {
			r.CreatedAt = now
		}
		r.CreatedAt = logTimestamp(r.CreatedAt)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := writeRequestFacts(tx, rows); err != nil {
			return err
		}
		return accumulateAccessHours(tx, rows, now)
	})
}

// Imported events already contributed to the source snapshots. Only write raw data.
func (s *gormLogStore) ImportNodeAccessLogs(ctx context.Context, rows []analyticsmodel.NodeAccessLog) error {
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		if rows[i].ID == 0 {
			return fmt.Errorf("access log import requires a stored ID")
		}
		normalizeAccessLogTime(&rows[i])
	}
	return withHourMigration(ctx, func(ctx context.Context) error {
		tx := db.DB(ctx)
		if err := sameHourPool(s.db, tx); err != nil {
			return err
		}
		return tx.Transaction(func(dbtx *gorm.DB) error { return writeRequestFacts(dbtx, rows) })
	})
}

func (s *gormLogStore) List(ctx context.Context, query model.OpenFlareAccessLogQuery) ([]*model.OpenFlareAccessLog, error) {
	f := toNodeAccessLogFilter(query)
	order, err := nodeAccessLogOrderClauseGORM(f.SortBy, f.SortOrder)
	if err != nil {
		return nil, err
	}
	var rows []analyticsmodel.NodeAccessLog
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Order(order)
	// 对齐 CH ListNodeAccessLogs 的 0-based 分页：仅 PageSize>0 时 LIMIT/OFFSET（Page<0 归零），
	// PageSize<=0 时与 CH 一致不加分页（返回全部匹配行）。
	q = applyNodeAccessLogPagination(q, f)
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	if f.RequestID != "" {
		if err := hydrateRequestEvents(ctx, s, rows); err != nil {
			return nil, err
		}
	}
	return fromAnalyticsNodeAccessLogs(rows), nil
}

func (s *gormLogStore) Count(ctx context.Context, query model.OpenFlareAccessLogQuery) (int64, int64, int64, error) {
	f := toNodeAccessLogFilter(query)
	// 对齐 CH CountNodeAccessLogs：单次扫描聚合 total/uniq IP/bytes_sent；
	// distinct IP 排除空 remote_addr（uniqExactIf(remote_addr, remote_addr != '')，
	// 由 distinctNonEmptyCountSQL 按方言处理 PG FILTER / SQLite CASE 差异）。
	type row struct {
		Total     int64
		UniqIP    int64
		BytesSent int64
	}
	var out row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	q = q.Select("COUNT(*) AS total, " + distinctNonEmptyCountSQL(s.db, "remote_addr") + " AS uniq_ip, COALESCE(SUM(bytes_sent),0) AS bytes_sent")
	if err := q.Scan(&out).Error; err != nil {
		return 0, 0, 0, err
	}
	return out.Total, out.UniqIP, out.BytesSent, nil
}

func (s *gormLogStore) TrafficSummary(ctx context.Context, query model.OpenFlareAccessLogQuery) (analyticsmodel.OpenFlareAccessLogTrafficSummary, error) {
	f := toNodeAccessLogFilter(query)
	var out struct {
		RequestCount   int64
		Status4xxCount int64 `gorm:"column:status_4xx_count"`
		ErrorCount     int64
		UniqueIPCount  int64
		BytesSent      int64
		RequestLength  int64
		NodeCount      int64
	}
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	err := q.Select(`
        COUNT(*) AS request_count,
        COUNT(*) FILTER (WHERE status_code >= 400 AND status_code < 500) AS status_4xx_count,
        COUNT(*) FILTER (WHERE status_code >= 500) AS error_count,
        ` + distinctNonEmptyCountSQL(s.db, "remote_addr") + ` AS unique_ip_count,
        COALESCE(SUM(bytes_sent),0) AS bytes_sent,
        COALESCE(SUM(request_length),0) AS request_length,
        ` + distinctNonEmptyCountSQL(s.db, "node_id") + ` AS node_count`).Scan(&out).Error
	if err != nil {
		return analyticsmodel.OpenFlareAccessLogTrafficSummary{}, err
	}
	return analyticsmodel.OpenFlareAccessLogTrafficSummary{
		RequestCount:   out.RequestCount,
		Status4xxCount: out.Status4xxCount,
		ErrorCount:     out.ErrorCount,
		UniqueIPCount:  out.UniqueIPCount,
		BytesSent:      out.BytesSent,
		RequestLength:  out.RequestLength,
		NodeCount:      out.NodeCount,
	}, nil
}

func (s *gormLogStore) ValueCounts(ctx context.Context, query model.OpenFlareAccessLogQuery, column string, limit int) ([]analyticsmodel.OpenFlareAccessLogValueCount, error) {
	col, ok := nodeAccessLogValueColumn(column)
	if !ok {
		return nil, fmt.Errorf("unsupported value count column: %s", column)
	}
	f := toNodeAccessLogFilter(query)
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	// 数值列（如 status_code）扫描进 string 会报错，统一经方言 CAST(... AS TEXT) 转文本。
	q = q.Select(textCastSQL(s.db, col) + " AS value, COUNT(*) AS count")
	type row struct {
		Value string
		Count int64
	}
	var rows []row
	if err := q.Group(col).Order("count DESC").Limit(limitOr(limit, defaultTopN)).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.OpenFlareAccessLogValueCount, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.OpenFlareAccessLogValueCount{Value: r.Value, Count: r.Count}
	}
	return out, nil
}

func (s *gormLogStore) NodeAggregates(ctx context.Context, query model.OpenFlareAccessLogQuery) ([]analyticsmodel.OpenFlareAccessLogNodeAggregate, error) {
	f := toNodeAccessLogFilter(query)
	type row struct {
		NodeID        string
		RequestCount  int64
		ErrorCount    int64
		UniqueIPCount int64
	}
	var rows []row
	q := applyNodeAccessLogFilter(s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}), f)
	// 对齐 CH NodeAggregatesNodeAccessLogs：distinct IP 排除空 remote_addr；空 node_id 不参与聚合。
	q = q.Select("node_id, COUNT(*) AS request_count, COUNT(*) FILTER (WHERE status_code >= 500) AS error_count, " + distinctNonEmptyCountSQL(s.db, "remote_addr") + " AS unique_ip_count").
		Where("node_id <> ''")
	if err := q.Group("node_id").Order("request_count DESC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.OpenFlareAccessLogNodeAggregate, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.OpenFlareAccessLogNodeAggregate{NodeID: r.NodeID, RequestCount: r.RequestCount, ErrorCount: r.ErrorCount, UniqueIPCount: r.UniqueIPCount}
	}
	return out, nil
}

func (s *gormLogStore) RegionCounts(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareAccessLogRegionCount, error) {
	type row struct {
		Region           string  `gorm:"column:trimmed_region"`
		Count            int64   `gorm:"column:count"`
		AvgRequestTimeMs float64 `gorm:"column:avg_request_time_ms"`
		AvgTCPRTTUs      float64 `gorm:"column:avg_tcp_rtt_us"`
	}
	var rows []row
	q := s.db.WithContext(ctx).Model(&analyticsmodel.NodeAccessLog{}).
		Select("trim(region) AS trimmed_region, COUNT(*) AS count, COALESCE(AVG(CASE WHEN request_time_ms > 0 THEN request_time_ms END), 0) AS avg_request_time_ms, COALESCE(AVG(CASE WHEN tcp_rtt_us > 0 THEN tcp_rtt_us END), 0) AS avg_tcp_rtt_us").
		Where("trim(region) <> '' AND logged_at >= ?", since.UTC())
	// 空 nodeID 表示全节点聚合（对齐 CH 语义），仅非空时追加 node_id 过滤，
	// 避免 `node_id = ''` 恒空导致首页来源分布无数据。
	if nodeID = strings.TrimSpace(nodeID); nodeID != "" {
		q = q.Where("node_id = ?", nodeID)
	}
	if err := q.Group("trim(region)").Order("count DESC, trimmed_region ASC").Limit(limitOr(limit, defaultTopN)).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*model.OpenFlareAccessLogRegionCount, len(rows))
	for i, r := range rows {
		out[i] = &model.OpenFlareAccessLogRegionCount{
			Region:           r.Region,
			Count:            r.Count,
			AvgRequestTimeMs: sanitizeNonNegativeFloat(r.AvgRequestTimeMs),
			AvgTCPRTTMs:      sanitizeNonNegativeFloat(r.AvgTCPRTTUs / microsecondsPerMilli),
		}
	}
	return out, nil
}

func (s *gormLogStore) DeleteAll(ctx context.Context) (int64, error) {
	return s.deleteRequestFacts(ctx, "1 = 1")
}

func (s *gormLogStore) DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.deleteRequestFacts(ctx, "logged_at < ?", cutoff.UTC())
}

func (s *gormLogStore) DeleteByNodeBefore(ctx context.Context, nodeID string, before time.Time) (int64, error) {
	return s.deleteRequestFacts(ctx, "node_id = ? AND logged_at < ?", nodeID, before.UTC())
}

// ListForMigration 按 id 升序分页读取（迁移复制用）。
func (s *gormLogStore) ListForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NodeAccessLog, error) {
	rows, err := gormListForMigration[analyticsmodel.NodeAccessLog](ctx, s.db, afterID, limit)
	for i := range rows {
		normalizeAccessLogTime(&rows[i])
	}
	if err == nil {
		err = hydrateRequestEvents(ctx, s, rows)
	}
	return rows, err
}

// MigrationRange 返回 of_node_access_logs.logged_at 的最小/最大值（空表返回零值）。
// 用 ORDER BY ± LIMIT 1 经 GORM schema 扫描，SQLite/PG 方言时间转换一致。
func (s *gormLogStore) MigrationRange(ctx context.Context) (time.Time, time.Time, error) {
	return gormMigrationRange(ctx, s.db, "logged_at", analyticsmodel.NodeAccessLog{}, func(v *analyticsmodel.NodeAccessLog) time.Time {
		return v.LoggedAt
	})
}

// EnsurePartitions 幂等预建 PG 分区（按月）覆盖 [from, to] 月份；
// 非 PG 方言为 no-op（SQLite 无分区、CH 不走本实现）。
func (s *gormLogStore) EnsurePartitions(ctx context.Context, from, to time.Time) error {
	if !isPostgresDialect(s.db) {
		return nil
	}
	for _, table := range accessLogPartitionTables {
		if err := ensureMonthlyPartitions(s.db.WithContext(ctx), table, from, to); err != nil {
			return fmt.Errorf("ensure partitions of %s: %w", table, err)
		}
	}
	return nil
}

// DropEmptyPartitions 幂等清理 PG 空分区表：仅删除 before 月份之前、且无任何数据的分区
// （of_node_access_logs / w_user_access_logs 按月分区）；非 PG 方言为 no-op（SQLite 无分区、CH 不走本实现）。
func (s *gormLogStore) DropEmptyPartitions(ctx context.Context, before time.Time) error {
	if !isPostgresDialect(s.db) {
		return nil
	}
	for _, table := range accessLogPartitionTables {
		if err := pruneMonthlyPartitions(s.db.WithContext(ctx), table, before, true); err != nil {
			return err
		}

	}
	return nil
}
