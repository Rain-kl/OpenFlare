// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm"
)

type gormDB = gorm.DB

// 常用批处理/分页默认值与常量（mnd 禁魔法数字）。
const (
	insertBatchSize   = 500  // GORM 分批落库批次大小
	defaultTopN       = 10   // 维度 Top-N 默认返回条数
	migrationPageSize = 100  // 迁移复制每页条数
	defaultPageSize   = 20   // 用户访问日志默认分页大小
	hourBucketSeconds = 3600 // 小时级聚合分桶秒数
	topUserAgents     = 100  // 浏览器/系统/设备分布按 user_agent 分组取 TopN

	// List 次排序列（与 CH nodeAccessLogOrderClause 对齐）。
	sortColumnStatusCode = "status_code"
	sortColumnRemoteAddr = "remote_addr"
	sortColumnHost       = "host"
	sortColumnPath       = "path"

	latencyRoundScale    = 100.0  // 延迟均值保留两位小数
	microsecondsPerMilli = 1000.0 // tcp_rtt_us (µs) 换算为 ms
)

// gormLogStore 是 PG/SQLite 共用的 GORM 日志存储实现。
type gormLogStore struct {
	db *gorm.DB
	// skipFreeze 为 true 时跳过迁移冻结检查（仅迁移目标 store 使用）。
	skipFreeze bool
}

func newGormStore(db *gorm.DB) *gormLogStore { return &gormLogStore{db: db} }

// 编译期断言：gormLogStore 实现 AccessLogStore/ObservabilityStore/StatusStore；
// userAccessLogGormStore 实现 UserAccessLogStore。
var (
	_ AccessLogStore     = (*gormLogStore)(nil)
	_ ObservabilityStore = (*gormLogStore)(nil)
	_ StatusStore        = (*gormLogStore)(nil)
	_ UserAccessLogStore = (*userAccessLogGormStore)(nil)
)

// ActiveDatabase 返回 gorm 分支的日志主库名（按方言：postgres|sqlite）。
func (s *gormLogStore) ActiveDatabase(_ context.Context) (string, error) {
	if isPostgresDialect(s.db) {
		return dbNamePostgres, nil
	}
	return dbNameSQLite, nil
}

// ClickHouseOperationalStats 非 CH 激活时返回 nil（StatusStore 接口约定）。
func (s *gormLogStore) ClickHouseOperationalStats(_ context.Context) (*analyticsmodel.ClickHouseOperationalStats, error) {
	return nil, nil
}

// ensureWritable 冻结期拒绝写入。
func (s *gormLogStore) ensureWritable(ctx context.Context) error {
	if !s.skipFreeze && Migrating(ctx) {
		return ErrMigrating
	}
	return nil
}

// countToUint64 将 COUNT 结果转为 uint64（COUNT 非负；防御负值避免 int64→uint64 溢出告警）。
func countToUint64(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}

// nodeIDScope 附加 node_id 过滤；空 nodeID 表示全部节点（与 CH 语义一致）。
func nodeIDScope(q *gorm.DB, nodeID string) *gorm.DB {
	if nodeID == "" {
		return q
	}
	return q.Where("node_id = ?", nodeID)
}

func limitOr(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// offsetOf 返回用户访问日志分页偏移（1-based，镜像 CH ListAccessLogs：page<1 归 1、
// pageSize<1 用 20、offset=(page-1)*pageSize）。节点访问日志不经过本函数，走
// applyNodeAccessLogPagination（0-based，与 CH node_access_log 路径一致）。
func offsetOf(page, pageSize int) int {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = defaultPageSize
	}
	return (page - 1) * pageSize
}

func clampInt32(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

func batchInsertAnalyticsRows[T any](ctx context.Context, s *gormLogStore, rows []T, prepare func(row *T, now time.Time)) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	now := time.Now().UTC()
	for i := range rows {
		prepare(&rows[i], now)
	}
	return s.db.WithContext(ctx).CreateInBatches(rows, insertBatchSize).Error
}

func gormDeleteAll[T any](ctx context.Context, s *gormLogStore, rowModel T) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	res := s.db.WithContext(ctx).Where("1 = 1").Delete(rowModel)
	return res.RowsAffected, res.Error
}

func gormDeleteBefore[T any](ctx context.Context, s *gormLogStore, rowModel T, condition string, cutoff time.Time) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	res := s.db.WithContext(ctx).Where(condition, cutoff).Delete(rowModel)
	return res.RowsAffected, res.Error
}

func (s *gormLogStore) checkLogExportKeys(ctx context.Context, table string) error {
	var invalid bool
	if err := s.db.WithContext(ctx).Raw(`SELECT EXISTS (
		SELECT id FROM ` + table + ` GROUP BY id HAVING id <= 0 OR count(*) > 1
	)`).Scan(&invalid).Error; err != nil {
		return err
	}
	if invalid {
		return errInvalidLogExportKeys
	}
	return nil
}

// A microsecond column compares >= and < against the next representable time.
func ceilLogMicrosecond(t time.Time) time.Time {
	if rounded := t.Truncate(time.Microsecond); rounded.Before(t) {
		return rounded.Add(time.Microsecond)
	}
	return t
}

func gormListForMigration[T any](ctx context.Context, gdb *gorm.DB, afterID uint64, limit int) ([]T, error) {
	var rows []T
	q := gdb.WithContext(ctx).Model(new(T)).
		Where("id > ?", afterID).
		Order("id ASC").
		Limit(limitOr(limit, migrationPageSize))
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// gormMigrationRange 按时间列 ORDER BY ± LIMIT 1 取首尾记录（经 GORM schema 扫描，
// 避免 SQLite 时间存文本导致 MIN/MAX 原始 Scan 失败）；空表返回两个零值。
func gormMigrationRange[T any](
	ctx context.Context,
	gdb *gorm.DB,
	column string,
	rowModel T,
	timeOf func(*T) time.Time,
) (time.Time, time.Time, error) {
	var first, last T
	found := false
	for _, order := range []string{"ASC", "DESC"} {
		out := &first
		if order == "DESC" {
			out = &last
		}
		res := gdb.WithContext(ctx).Model(rowModel).Order(column + " " + order).Limit(1).Take(out)
		if res.Error != nil && !errors.Is(res.Error, gorm.ErrRecordNotFound) {
			return time.Time{}, time.Time{}, fmt.Errorf("query migration range %s: %w", column, res.Error)
		}
		if res.Error == nil {
			found = true
		}
	}
	if !found {
		return time.Time{}, time.Time{}, nil
	}
	return timeOf(&first).UTC(), timeOf(&last).UTC(), nil
}

func (s *gormLogStore) CheckObservabilityExport(ctx context.Context) error {
	return checkObservabilityKeys(ctx, s.checkLogExportKeys)
}

func checkObservabilityKeys(ctx context.Context, check func(context.Context, string) error) error {
	for _, table := range []string{
		analyticsmodel.NodeMetricSnapshot{}.TableName(), analyticsmodel.NodePingRecord{}.TableName(),
		analyticsmodel.NetworkQualitySample{}.TableName(), analyticsmodel.DNSMetricSnapshot{}.TableName(), analyticsmodel.ComputeMetricSnapshot{}.TableName(),
	} {
		if err := check(ctx, table); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
	}
	return nil
}

// SQLite can retain nanosecond timestamps. Stream both node timestamps in
// one pass so a switch never rounds a legacy event across a query boundary.
func (s *gormLogStore) checkAccessExport(ctx context.Context, table, kind string, columns ...string) error {
	if err := s.checkLogExportKeys(ctx, table); err != nil {
		return err
	}
	first := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	last := time.Unix(0, math.MaxInt64).Truncate(time.Microsecond).UTC()
	query := s.db.WithContext(ctx).Table(table)
	if isPostgresDialect(s.db) {
		for _, col := range columns {
			query = query.Or(col+" < ? OR "+col+" > ?", first, last)
		}
		var id uint64
		result := query.Select("id").Limit(1).Scan(&id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 0 {
			return fmt.Errorf("%s time for id %d outside the ClickHouse range", kind, id)
		}
		return nil
	}
	rows, err := query.Select(append([]string{"id"}, columns...)).Rows()
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var id uint64
	stamps := make([]time.Time, len(columns))
	dest := []any{&id}
	for i := range stamps {
		dest = append(dest, &stamps[i])
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		for _, t := range stamps {
			if t.Before(first) || t.After(last) || t.Nanosecond()%1000 != 0 {
				return fmt.Errorf("%s time for id %d cannot be copied to ClickHouse without loss", kind, id)
			}
		}
	}
	return rows.Err()
}
