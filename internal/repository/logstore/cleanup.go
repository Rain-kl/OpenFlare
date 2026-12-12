// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// CleanupSummary 汇总本次清理结果。
type CleanupSummary struct {
	ActiveDatabase string `json:"active_database"`
	// RetentionDays 访问日志（节点访问/用户访问）保留天数，按日志库读取。
	RetentionDays int `json:"retention_days"`
	// MetricRetentionDays 性能指标（CPU/内存/磁盘/网络）保留天数，三库共用短留存。
	MetricRetentionDays int   `json:"metric_retention_days"`
	Deleted             int64 `json:"deleted"`
	// Tables 记录本次清理的物理表简写名（去掉 of_ 前缀，如 node_access_logs 对应
	// of_node_access_logs；CH 侧物理表名相同，简写仅便于状态展示）。
	Tables []string `json:"tables"`
}

// defaultLogRetentionDays 默认日志保留天数（配置缺失/非法时回退）。
const defaultLogRetentionDays = 90

// defaultMetricRetentionDays 默认性能指标保留天数（配置缺失/非法时回退）。
// 性能数据价值衰减快，默认短留存（3 天）。
const defaultMetricRetentionDays = 3

// partitionLeadMonths 清理时确保「当前月 + 未来 2 个月」分区持续存在。
const partitionLeadMonths = 2

// accessLogPartitionTables 按月分区的访问日志表（分区预建/空分区清理共用）。
var accessLogPartitionTables = []string{
	analyticsmodel.NodeAccessLog{}.TableName(),
	analyticsmodel.RequestSecurityEvent{}.TableName(),
	analyticsmodel.RequestDetail{}.TableName(),
	analyticsmodel.TemporalEvidence{}.TableName(),
	analyticsmodel.UserAccessLog{}.TableName(),
}

func readPositiveDaysConfig(ctx context.Context, key string, defaultDays int, label string) int {
	v, err := getConfig(ctx, key)
	if err != nil {
		if !errors.Is(err, errConfigReaderNotWired) {
			logger.ErrorF(ctx, "Failed to read %s retention configuration (key=%s); using default of %d days: %v", label, key, defaultDays, err)
		}
		return defaultDays
	}
	days, perr := strconv.Atoi(v)
	if perr != nil || days <= 0 {
		logger.ErrorF(ctx, "Invalid %s retention configuration (key=%s, value=%q); using default of %d days", label, key, v, defaultDays)
		return defaultDays
	}
	return days
}

// retentionDaysForDatabase 按给定日志库读取保留天数（默认 90）。
func retentionDaysForDatabase(ctx context.Context, dbName string) int {
	key := model.ConfigKeyLogRetentionDaysPostgres
	switch dbName {
	case dbNameSQLite:
		key = model.ConfigKeyLogRetentionDaysSQLite
	case dbNameClickHouse:
		key = model.ConfigKeyLogRetentionDaysClickHouse
	}
	return readPositiveDaysConfig(ctx, key, defaultLogRetentionDays, "log")
}

// metricRetentionDays 读取性能指标保留天数（三库共用，默认 3 天）。
func metricRetentionDays(ctx context.Context) int {
	return readPositiveDaysConfig(ctx, model.ConfigKeyMetricRetentionDays, defaultMetricRetentionDays, "metric")
}

// CleanupExpired 按当前激活库保留天数清理过期日志（每日由 system_cleanup 调用）：
// 访问日志（节点访问/用户访问）按 log_retention_days_* 清理；
// 性能指标（CPU/内存/磁盘/网络）按三库共用的短留存 metric_retention_days 清理。
func CleanupExpired(ctx context.Context) (*CleanupSummary, error) {
	var summary *CleanupSummary
	err := WriteActive(ctx, func(ctx context.Context, s *Store) error {
		var err error
		summary, err = cleanupActiveStore(ctx, s)
		return err
	})
	return summary, err
}

func cleanupActiveStore(ctx context.Context, s *Store) (*CleanupSummary, error) {
	dbName, err := s.Status.ActiveDatabase(ctx)
	if err != nil {
		return nil, err
	}
	days := retentionDaysForDatabase(ctx, dbName)
	metricDays := metricRetentionDays(ctx)
	now := time.Now().UTC()
	cutoff := now.AddDate(0, 0, -days)
	metricCutoff := now.AddDate(0, 0, -metricDays)
	summary := &CleanupSummary{ActiveDatabase: dbName, RetentionDays: days, MetricRetentionDays: metricDays, Tables: []string{}}

	// Capture may be off today; expire previously stored projections by
	// their original deadlines, never by the current capture policy.
	if err := cleanupTable("request_details", func() (int64, error) {
		return s.AccessLogs.DeleteExpiredRequestDetails(ctx, now)
	}, summary); err != nil {
		return nil, err
	}
	if err := pruneAccessReceipts(ctx, now); err != nil {
		return nil, fmt.Errorf("prune access delivery receipts: %w", err)
	}
	if err := PruneActiveCapacity(ctx, s, now); err != nil {
		return nil, fmt.Errorf("cleanup capacity hours: %w", err)
	}
	if err := cleanupTable("access_hours", func() (int64, error) { return CleanupAccessHours(ctx, s, now) }, summary); err != nil {
		return nil, err
	}
	// PG 分区表仅在迁移时预建「当前+2 月」分区，此处确保分区持续存在，
	// 否则跨月后新写入会报 "no partition of relation found"（SQLite/CH 为 no-op）。
	if err := s.AccessLogs.EnsurePartitions(ctx, now, now.AddDate(0, partitionLeadMonths, 0)); err != nil {
		return nil, fmt.Errorf("ensure partitions: %w", err)
	}

	// 先直接删除完全过期的整月分区（比逐行 DELETE 快几个数量级、无 MVCC/WAL 负担），
	// 再对边界月份执行 DeleteBefore（边界月仍可能含未过期数据，不可整表删）。
	if err := s.AccessLogs.DropExpiredPartitions(ctx, cutoff); err != nil {
		return nil, fmt.Errorf("drop expired partitions: %w", err)
	}

	if err := cleanupTable("node_access_logs", func() (int64, error) {
		return s.AccessLogs.DeleteBefore(ctx, cutoff)
	}, summary); err != nil {
		return nil, err
	}

	if err := cleanupTable("user_access_logs", func() (int64, error) {
		return s.UserAccessLogs.DeleteBefore(ctx, cutoff)
	}, summary); err != nil {
		return nil, err
	}

	// 过期数据删除后清理旧月份空分区表，避免分区表无限累积；
	// 仅删「当前月之前」且无数据的分区（best-effort，失败不阻断数据保留清理）。
	if err := s.AccessLogs.DropEmptyPartitions(ctx, now); err != nil {
		logger.WarnF(ctx, "drop empty log partitions failed: %v", err)
	}

	if err := cleanupTable("metric_snapshots", func() (int64, error) {
		return s.Observability.DeleteMetricSnapshotsBefore(ctx, metricCutoff)
	}, summary); err != nil {
		return nil, err
	}
	if err := cleanupTable("ping_records", func() (int64, error) {
		return s.Observability.DeletePingRecordsBefore(ctx, metricCutoff)
	}, summary); err != nil {
		return nil, err
	}
	if err := cleanupTable("network_quality_samples", func() (int64, error) {
		return s.Observability.DeleteNetworkQualitySamplesBefore(ctx, metricCutoff)
	}, summary); err != nil {
		return nil, err
	}
	if err := cleanupTable("dns_metric_snapshots", func() (int64, error) {
		return s.Observability.DeleteDNSMetricSnapshotsBefore(ctx, metricCutoff)
	}, summary); err != nil {
		return nil, err
	}
	if err := cleanupTable("compute_metric_snapshots", func() (int64, error) {
		return s.Observability.DeleteComputeMetricSnapshotsBefore(ctx, metricCutoff)
	}, summary); err != nil {
		return nil, err
	}
	return summary, nil
}

func cleanupTable(name string, fn func() (int64, error), summary *CleanupSummary) error {
	n, err := fn()
	if err != nil {
		return fmt.Errorf("cleanup %s: %w", name, err)
	}
	summary.Deleted += n
	summary.Tables = append(summary.Tables, name)
	return nil
}

// partitionNameMonth 解析按月分区表名 <table>_YYYYMM 的所属月份；命名不匹配返回 (零值, false)。
func partitionNameMonth(table, name string) (time.Time, bool) {
	suffix, ok := strings.CutPrefix(name, table+"_")
	if !ok || len(suffix) != 6 {
		return time.Time{}, false
	}
	m, err := time.Parse("200601", suffix)
	if err != nil {
		return time.Time{}, false
	}
	return m, true
}
