// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

// userAccessLogGormStore 实现 UserAccessLogStore。gormLogStore 已占用 List/Count 方法名
// （AccessLogStore 接口），Go 不允许同一类型声明同名不同签名的方法，故用户访问日志
// 用独立类型复用同一 *gorm.DB。
type userAccessLogGormStore struct {
	*gormLogStore
}

func newUserAccessLogGormStore(db *gormDB) *userAccessLogGormStore {
	return &userAccessLogGormStore{gormLogStore: newGormStore(db)}
}

func (s *userAccessLogGormStore) ValidateForExport(ctx context.Context) error {
	if err := s.checkLogExportKeys(ctx, analyticsmodel.UserAccessLog{}.TableName()); err != nil {
		return err
	}
	first := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	last := time.Unix(0, math.MaxInt64).Truncate(time.Microsecond).UTC()
	query := s.db.WithContext(ctx).Model(&analyticsmodel.UserAccessLog{})
	if isPostgresDialect(s.db) {
		var id uint64
		result := query.Select("id").Where("created_at < ? OR created_at > ?", first, last).Limit(1).Scan(&id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 0 {
			return fmt.Errorf("audit time for id %d outside the ClickHouse range", id)
		}
		return nil
	}
	// SQLite may contain legacy nanosecond values in more than one timestamp format.
	rows, err := query.Select("id, created_at").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint64
		var createdAt time.Time
		if err := rows.Scan(&id, &createdAt); err != nil {
			return err
		}
		if createdAt.Before(first) || createdAt.After(last) || createdAt.Nanosecond()%1000 != 0 {
			return fmt.Errorf("audit time for id %d cannot be copied to ClickHouse without loss", id)
		}
	}
	return rows.Err()
}

// BatchInsert 是 batchwriter flush 目标：GORM 分批落库。
func (s *userAccessLogGormStore) BatchInsert(ctx context.Context, logs []analyticsmodel.UserAccessLog) error {
	return batchInsertAnalyticsRows(ctx, s.gormLogStore, logs, func(row *analyticsmodel.UserAccessLog, _ time.Time) {
		if row.ID == 0 {
			row.ID = idgen.NextUint64ID()
		}
		row.CreatedAt = sqliteLogTime(s.db, row.CreatedAt)
	})
}

// DeleteAll 清空全部用户访问日志（迁移「覆盖目标库已有日志」幂等前提用）。
func (s *userAccessLogGormStore) DeleteAll(ctx context.Context) (int64, error) {
	return gormDeleteAll(ctx, s.gormLogStore, &analyticsmodel.UserAccessLog{})
}

func (s *userAccessLogGormStore) DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return gormDeleteBefore(ctx, s.gormLogStore, &analyticsmodel.UserAccessLog{}, "created_at < ?", cutoff.UTC())
}

// ListForMigration 按 id 升序分页读取（迁移复制用）。
func (s *userAccessLogGormStore) ListForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.UserAccessLog, error) {
	return gormListForMigration[analyticsmodel.UserAccessLog](ctx, s.db, afterID, limit)
}

// MigrationRange 返回 w_user_access_logs.created_at 的最小/最大值（空表返回零值）。
func (s *userAccessLogGormStore) MigrationRange(ctx context.Context) (time.Time, time.Time, error) {
	return gormMigrationRange(ctx, s.db, "created_at", analyticsmodel.UserAccessLog{}, func(v *analyticsmodel.UserAccessLog) time.Time {
		return v.CreatedAt
	})
}

func (s *userAccessLogGormStore) Count(ctx context.Context, filter analyticsmodel.AccessLogFilter) (uint64, error) {
	where, args, ok := s.buildUserAccessLogWhere(filter)
	if !ok {
		return 0, nil
	}
	var total int64
	if err := s.db.WithContext(ctx).Model(&analyticsmodel.UserAccessLog{}).Where(where, args...).Count(&total).Error; err != nil {
		return 0, err
	}
	return countToUint64(total), nil
}

func (s *userAccessLogGormStore) List(ctx context.Context, filter analyticsmodel.AccessLogFilter, page, pageSize int) ([]analyticsmodel.UserAccessLog, uint64, error) {
	where, args, ok := s.buildUserAccessLogWhere(filter)
	if !ok {
		return []analyticsmodel.UserAccessLog{}, 0, nil
	}
	var total int64
	if err := s.db.WithContext(ctx).Model(&analyticsmodel.UserAccessLog{}).Where(where, args...).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []analyticsmodel.UserAccessLog{}, 0, nil
	}
	var rows []analyticsmodel.UserAccessLog
	q := s.db.WithContext(ctx).Where(where, args...).Order("created_at DESC, id DESC")
	if err := q.Limit(limitOr(pageSize, defaultPageSize)).Offset(offsetOf(page, pageSize)).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, countToUint64(total), nil
}

// buildUserAccessLogWhere 构建用户访问日志过滤条件（Count/List 共用，保证口径一致）。
// 镜像 CH buildCHUserAccessLogFilterClause：user_id IN、path LIKE '%trim(path)%'、
// StartTime 闭区间 >=、EndTime 闭区间 <=（与 CH 一致）；空非 nil UserIDs 视为无匹配（ok=false）。
func (s *userAccessLogGormStore) buildUserAccessLogWhere(filter analyticsmodel.AccessLogFilter) (string, []any, bool) {
	if filter.UserIDs != nil && len(filter.UserIDs) == 0 {
		return "", nil, false
	}
	var parts []string
	var args []any
	if filter.UserIDs != nil {
		parts = append(parts, "user_id IN ?")
		args = append(args, filter.UserIDs)
	}
	if trimmed := strings.TrimSpace(filter.Path); trimmed != "" {
		parts = append(parts, `path LIKE ? ESCAPE '\'`)
		args = append(args, "%"+util.EscapeLike(trimmed)+"%")
	}
	if filter.StartTime != nil {
		parts = append(parts, "created_at >= ?")
		args = append(args, sqliteLogTime(s.db, *filter.StartTime))
	}
	if filter.EndTime != nil {
		parts = append(parts, "created_at <= ?")
		args = append(args, sqliteLogTime(s.db, *filter.EndTime))
	}
	if len(parts) == 0 {
		// GORM 对裸字符串 "1" 会误判为按主键查询，统一用显式恒真条件。
		return "1 = 1", args, true
	}
	return strings.Join(parts, " AND "), args, true
}

func (s *userAccessLogGormStore) GetDailyTrend(ctx context.Context, start time.Time, days int) ([]analyticsmodel.DailyTrend, error) {
	start = sqliteLogTime(s.db, start)
	if days <= 0 {
		days = 7
	}
	type row struct {
		Date string
		Cnt  uint64
	}
	dateSQL := dailyTrendDateSQL(s.db)
	query := s.db.WithContext(ctx).Model(&analyticsmodel.UserAccessLog{}).
		Select(dateSQL + " AS date, COUNT(*) AS cnt")
	if isPostgresDialect(s.db) {
		query = query.Where("created_at >= ?", start)
	} else {
		query = query.Where(dateSQL+" >= ?", start.Format(time.DateOnly))
	}
	var rows []row
	err := query.Group("date").Order("date ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[string]uint64, len(rows))
	for _, r := range rows {
		counts[r.Date] = r.Cnt
	}
	return fillDailyTrend(start, days, counts), nil
}

func fillDailyTrend(start time.Time, days int, counts map[string]uint64) []analyticsmodel.DailyTrend {
	trend := make([]analyticsmodel.DailyTrend, 0, days)
	for i := range days {
		date := start.AddDate(0, 0, i).Format(time.DateOnly)
		trend = append(trend, analyticsmodel.DailyTrend{Date: date, Count: counts[date]})
	}
	return trend
}

func (s *userAccessLogGormStore) GetBrowserDistribution(ctx context.Context, startTime time.Time) ([]analyticsmodel.BrowserShare, error) {
	type row struct {
		UserAgent string
		Cnt       uint64
	}
	var rows []row
	err := s.db.WithContext(ctx).Model(&analyticsmodel.UserAccessLog{}).
		Select("user_agent, COUNT(*) AS cnt").
		Where("created_at >= ?", sqliteLogTime(s.db, startTime)).
		Group("user_agent").Order("cnt DESC").Limit(topUserAgents).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[string]uint64)
	for _, r := range rows {
		counts[analyticsmodel.ParseBrowserName(r.UserAgent)] += r.Cnt
	}
	out := make([]analyticsmodel.BrowserShare, 0, len(counts))
	for label, count := range counts {
		out = append(out, analyticsmodel.BrowserShare{Browser: label, Count: count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out, nil
}

func (s *userAccessLogGormStore) GetTopActiveUsers(ctx context.Context, startTime time.Time, limit int) ([]analyticsmodel.TopUser, error) {
	type row struct {
		UserID uint64
		Cnt    uint64
	}
	var rows []row
	err := s.db.WithContext(ctx).Model(&analyticsmodel.UserAccessLog{}).
		Select("user_id, COUNT(*) AS cnt").
		Where("user_id <> 0 AND created_at >= ?", sqliteLogTime(s.db, startTime)).
		Group("user_id").Order("cnt DESC").Limit(limitOr(limit, defaultTopN)).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]analyticsmodel.TopUser, len(rows))
	for i, r := range rows {
		out[i] = analyticsmodel.TopUser{UserID: r.UserID, Count: r.Cnt}
	}
	return out, nil
}
