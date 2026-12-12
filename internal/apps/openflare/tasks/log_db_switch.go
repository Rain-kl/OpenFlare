// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	copyBatchSize           = 1000
	logSwitchCleanupTimeout = 5 * time.Second
)

// 迁移目标库名常量（normalizeTarget 归一化后的取值）。
const (
	targetPostgres   = "postgres"
	targetSQLite     = "sqlite"
	targetClickHouse = "clickhouse"
)

type logDBSwitchPayload struct {
	Target string `json:"target"`
}

// LogDBSwitchHandler 切换日志数据库任务处理器。
type LogDBSwitchHandler struct{}

// ValidatePayload 校验并规范化参数。
func (h *LogDBSwitchHandler) ValidatePayload(payload []byte) ([]byte, error) {
	var p logDBSwitchPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, fmt.Errorf("failed to parse parameters: %w", err)
	}
	p.Target = normalizeTarget(p.Target)
	if !validTarget(p.Target) {
		return nil, fmt.Errorf("invalid target log database: %s", p.Target)
	}
	out, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeTarget(v string) string {
	switch v {
	case targetPostgres, "postgresql":
		return targetPostgres
	case targetSQLite, "sqlite3":
		return targetSQLite
	case targetClickHouse, "ch":
		return targetClickHouse
	}
	return v
}

func validTarget(v string) bool {
	return v == targetPostgres || v == targetSQLite || v == targetClickHouse
}

// Execute 执行迁移。
func (h *LogDBSwitchHandler) Execute(ctx context.Context, payload []byte) (_ *task.TaskResult, retErr error) {
	var p logDBSwitchPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, fmt.Errorf("failed to parse parameters: %w", err)
	}
	p.Target = normalizeTarget(p.Target)
	if err := validateSwitch(ctx, p.Target); err != nil {
		return nil, err
	}
	if err := logstore.BeginMigration(ctx); err != nil {
		return nil, err
	}
	completed := false
	defer func() {
		if completed {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logSwitchCleanupTimeout)
		defer cancel()
		if err := finishMigration(cleanupCtx, ""); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("failed to release log database migration: %w", err))
		}
	}()
	refreshLogDatabaseConfig(ctx, model.ConfigKeyLogDBMigration)

	// A different worker may have switched the database before this task acquired the marker.
	if err := validateSwitch(ctx, p.Target); err != nil {
		return nil, err
	}
	source, err := currentLogDatabase(ctx)
	if err != nil {
		return nil, err
	}
	task.AppendLog(ctx, "Starting log database migration: %s -> %s", source, p.Target)
	// A relational destination can roll back the entire copy and the active
	// marker together. ClickHouse is retried from the unchanged source instead.
	migrate := func(ctx context.Context) error {
		if err := copyFrozenLogs(ctx, source, p.Target); err != nil {
			return err
		}
		return logstore.FinishMigration(ctx, p.Target)
	}
	if p.Target == targetClickHouse {
		err = migrate(ctx)
	} else {
		err = db.WithinTx(ctx, migrate)
	}
	if err != nil {
		return nil, err
	}
	refreshAfterMigration(ctx, p.Target)
	completed = true
	task.AppendLog(ctx, "Log database switched to %s; writes resumed", p.Target)
	return &task.TaskResult{Message: fmt.Sprintf("Log database switched from %s to %s", source, p.Target)}, nil
}

func checkSwitchDetails(ctx context.Context, logs logstore.AccessLogStore, target bool) error {
	err := logs.CheckRequestDetailsEmpty(ctx)
	if !errors.Is(err, logstore.ErrRequestDetailsPending) {
		return err
	}
	if target {
		return fmt.Errorf("target: %w; scheduled cleanup only runs on the active database; select a clean migrated target", err)
	}
	return fmt.Errorf("source: %w; disable capture and wait for expiry and a successful system cleanup before retrying", err)
}

func copyFrozenLogs(ctx context.Context, source, target string) error {
	ctx = db.WithPrimaryReads(ctx)
	src, err := logstore.Build(ctx, source)
	if err != nil {
		return err
	}
	dst, err := logstore.BuildForMigration(ctx, target)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := checkSwitchDetails(ctx, src.AccessLogs, false); err != nil {
		return fmt.Errorf("validate source request details: %w", err)
	}
	if err := src.AccessLogs.CheckAccessLogExport(ctx, now); err != nil {
		return fmt.Errorf("validate source access logs: %w", err)
	}
	if err := src.UserAccessLogs.ValidateForExport(ctx); err != nil {
		return fmt.Errorf("validate source user audit logs: %w", err)
	}

	if err := src.Observability.CheckObservabilityExport(ctx); err != nil {
		return fmt.Errorf("validate source observability: %w", err)
	}
	if err := checkSwitchDetails(ctx, dst.AccessLogs, true); err != nil {
		return fmt.Errorf("validate target request details: %w", err)
	}
	hours, err := logstore.PrepareAccessHourTransfer(ctx, src, dst, now)
	if err != nil {
		return fmt.Errorf("validate access hours: %w", err)
	}

	capacity, err := logstore.PrepareFrozenCapacityTransfer(ctx, src, dst, now)
	if err != nil {
		return fmt.Errorf("validate capacity hours: %w", err)
	}
	defer func() {
		if err := capacity.Close(); err != nil {
			logger.WarnF(ctx, "Closing capacity migration index: %v", err)
		}
	}()

	// PG 目标：按源库时间范围预建分区，避免历史数据复制报 "no partition of relation found"。
	if err := ensureTargetPartitions(ctx, src, dst, target); err != nil {
		return err
	}

	// Clear only raw detail. Retained hours can outlive their source rows.
	if err := clearTargetLogTables(ctx, dst); err != nil {
		return err
	}

	// 逐表复制明细，独立转移仍在保留期内的小时统计。
	if err := copyAccessLogs(ctx, src, dst); err != nil {
		return err
	}
	if err := copyTemporal(ctx, src, dst); err != nil {
		return fmt.Errorf("copy temporal evidence: %w", err)
	}
	if err := copyUserAccessLogs(ctx, src, dst); err != nil {
		return err
	}
	if err := copyObservability(ctx, src, dst); err != nil {
		return err
	}

	if err := capacity.ApplyAndVerify(ctx); err != nil {
		return fmt.Errorf("transfer capacity hours: %w", err)
	}
	if err := hours.Apply(ctx); err != nil {
		return fmt.Errorf("transfer access hours: %w", err)
	}
	if err := hours.Verify(ctx); err != nil {
		return fmt.Errorf("verify access hours: %w", err)
	}

	return nil
}

func validateSwitch(ctx context.Context, target string) error {
	if !validTarget(target) {
		return errors.New("invalid target log database")
	}
	source, err := currentLogDatabase(ctx)
	if err != nil {
		return err
	}
	if source == target {
		return errors.New("target log database is already active; no migration is required")
	}
	switch target {
	case targetClickHouse:
		if !config.Config.ClickHouse.Enabled {
			return errors.New("ClickHouse is disabled; migration to ClickHouse is unavailable")
		}
	case targetPostgres:
		if !config.Config.Database.Enabled {
			return errors.New("PostgreSQL is disabled and SQLite is the primary database; migration to PostgreSQL is unavailable")
		}
	case targetSQLite:
		if config.Config.Database.Enabled {
			return errors.New("PostgreSQL is the primary database; SQLite cannot be selected for log storage")
		}
	}
	return nil
}

func currentLogDatabase(ctx context.Context) (string, error) {
	cfg, err := settings.GetAdminSystemConfigByKey(db.WithPrimaryReads(ctx), model.ConfigKeyLogDatabase)
	if err != nil {
		return "", fmt.Errorf("failed to read log database: %w", err)
	}
	if cfg.Value == "" {
		return "", errors.New("log database configuration is empty")
	}
	return cfg.Value, nil
}

func finishMigration(ctx context.Context, target string) error {
	if err := logstore.FinishMigration(ctx, target); err != nil {
		return err
	}
	refreshAfterMigration(ctx, target)
	return nil
}

func refreshAfterMigration(ctx context.Context, target string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logSwitchCleanupTimeout)
	defer cancel()
	refreshLogDatabaseConfig(ctx, model.ConfigKeyLogDBMigration)
	if target != "" {
		refreshLogDatabaseConfig(ctx, model.ConfigKeyLogDatabase)
		logstore.InvalidateCache()
	}
}

func refreshLogDatabaseConfig(ctx context.Context, key string) {
	if err := settings.InvalidateSystemConfigCache(ctx, key); err != nil {
		logger.WarnF(ctx, "Failed to invalidate log database setting %s: %v", key, err)
	}
}

func clearTargetLogTables(ctx context.Context, dst *logstore.Store) error {
	// 依次清空明细表：AccessLogs.DeleteAll、UserAccessLogs.DeleteAll、Observability.DeleteAll*
	// （SQLite/PG 用 DeleteAll；CH 用 TRUNCATE 语义）。
	if _, err := dst.AccessLogs.DeleteAll(ctx); err != nil {
		return fmt.Errorf("failed to clear target access logs: %w", err)
	}
	if _, err := dst.UserAccessLogs.DeleteAll(ctx); err != nil {
		return fmt.Errorf("failed to clear target user access logs: %w", err)
	}
	for _, fn := range []func(context.Context) (int64, error){
		dst.Observability.DeleteAllMetricSnapshots,
		dst.Observability.DeleteAllPingRecords,
		dst.Observability.DeleteAllNetworkQualitySamples,
		dst.Observability.DeleteAllDNSMetricSnapshots,
		dst.Observability.DeleteAllComputeMetricSnapshots,
	} {
		if _, err := fn(ctx); err != nil {
			return err
		}
	}
	return nil
}

// ensureTargetPartitions 目标为 PG 时，按源库时间范围（两表合并）预建分区，
// 否则复制历史数据会报 "no partition of relation found"；目标非 PG 为 no-op。
func ensureTargetPartitions(ctx context.Context, src, dst *logstore.Store, target string) error {
	if target != targetPostgres {
		return nil
	}
	from, to, err := migrationRange(ctx, src)
	if err != nil {
		return err
	}
	if from.IsZero() || to.IsZero() {
		task.AppendLog(ctx, "Source database contains no logs; skipping partition precreation")
		return nil
	}
	if err := dst.AccessLogs.EnsurePartitions(ctx, from, to.AddDate(0, 1, 0)); err != nil {
		return fmt.Errorf("failed to precreate target PostgreSQL partitions: %w", err)
	}
	task.AppendLog(ctx, "Precreated target PostgreSQL partitions from %s to %s", from.Format("2006-01"), to.Format("2006-01"))
	return nil
}

// migrationRange 合并源库节点访问日志（logged_at）与用户访问日志（created_at）
// 的最小/最大时间；任一表为空时忽略该表。
func migrationRange(ctx context.Context, src *logstore.Store) (time.Time, time.Time, error) {
	fromAccess, toAccess, err := src.AccessLogs.MigrationRange(ctx)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("failed to read source access log time range: %w", err)
	}
	fromUser, toUser, err := src.UserAccessLogs.MigrationRange(ctx)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("failed to read source user access log time range: %w", err)
	}
	fromTemporal, toTemporal, err := src.AccessLogs.TemporalRange(ctx)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("read temporal range: %w", err)
	}
	return pickBoundaryTime(pickBoundaryTime(fromAccess, fromUser, true), fromTemporal, true), pickBoundaryTime(pickBoundaryTime(toAccess, toUser, false), toTemporal, false), nil
}

func pickBoundaryTime(a, b time.Time, earlier bool) time.Time {
	switch {
	case a.IsZero():
		return b
	case b.IsZero():
		return a
	case earlier && a.Before(b), !earlier && a.After(b):
		return a
	default:
		return b
	}
}

// copyAccessLogs 从 src 复制节点访问日志到 dst。
func copyAccessLogs(ctx context.Context, src, dst *logstore.Store) error {
	return copyAnalyticsTable(ctx, "access_logs",
		src.AccessLogs.ListForMigration,
		dst.AccessLogs.ImportNodeAccessLogs,
		func(row analyticsmodel.NodeAccessLog) uint64 { return row.ID })
}

// The pair cursor is lossless even when multiple scenarios finish together.
// Verify each frozen page against the destination before flipping the pointer.
func copyTemporal(ctx context.Context, src, dst *logstore.Store) error {
	const batch = 256
	q := analyticsmodel.TemporalQuery{Limit: batch}
	for {
		page, err := src.AccessLogs.TemporalEvidence(ctx, q)
		if err != nil {
			return err
		}
		if len(page) > 0 {
			if err := dst.AccessLogs.BatchInsertTemporal(ctx, page); err != nil {
				return err
			}
		}
		got, err := dst.AccessLogs.TemporalEvidence(ctx, q)
		if err != nil {
			return err
		}
		if !slices.Equal(page, got) {
			return errors.New("temporal evidence verification failed")
		}
		if len(page) < batch {
			return nil
		}
		last := page[len(page)-1]
		q.Before, q.BeforeID = last.LoggedAt, last.EvidenceID
	}
}

// copyUserAccessLogs 从 src 复制用户访问日志到 dst（按 id 升序分批）。
func copyUserAccessLogs(ctx context.Context, src, dst *logstore.Store) error {
	return copyAnalyticsTable(ctx, "user_access_logs",
		src.UserAccessLogs.ListForMigration,
		dst.UserAccessLogs.BatchInsert,
		func(row analyticsmodel.UserAccessLog) uint64 { return row.ID })
}

// copyObservability 复制 5 张可观测表，每张表按 id 升序分批复制，
// 以每批最后一条 id 作为下一批游标（不使用 len 近似）。
func copyObservability(ctx context.Context, src, dst *logstore.Store) error {
	if err := copyAnalyticsTable(ctx, "metric_snapshots",
		src.Observability.ListMetricSnapshotsForMigration,
		dst.Observability.BatchInsertNodeMetricSnapshots,
		func(row analyticsmodel.NodeMetricSnapshot) uint64 { return row.ID }); err != nil {
		return err
	}
	if err := copyAnalyticsTable(ctx, "ping_records",
		src.Observability.ListPingRecordsForMigration,
		dst.Observability.BatchInsertNodePingRecords,
		func(row analyticsmodel.NodePingRecord) uint64 { return row.ID }); err != nil {
		return err
	}
	if err := copyAnalyticsTable(ctx, "network_quality_samples",
		src.Observability.ListNetworkQualitySamplesForMigration,
		dst.Observability.BatchInsertNetworkQualitySamples,
		func(row analyticsmodel.NetworkQualitySample) uint64 { return row.ID }); err != nil {
		return err
	}
	if err := copyAnalyticsTable(ctx, "dns_metric_snapshots",
		src.Observability.ListDNSMetricSnapshotsForMigration,
		dst.Observability.BatchInsertDNSMetricSnapshots,
		func(row analyticsmodel.DNSMetricSnapshot) uint64 { return row.ID }); err != nil {
		return err
	}
	return copyAnalyticsTable(ctx, "compute_metric_snapshots",
		src.Observability.ListComputeMetricSnapshotsForMigration,
		dst.Observability.BatchInsertComputeMetricSnapshots,
		func(row analyticsmodel.ComputeMetricSnapshot) uint64 { return row.ID })
}

// copyAnalyticsTable 按 id 升序分批复制单张日志/分析表；rowID 返回单行主键值。
func copyAnalyticsTable[T any](ctx context.Context, name string,
	list func(context.Context, uint64, int) ([]T, error),
	insert func(context.Context, []T) error,
	rowID func(T) uint64,
) error {
	var lastID uint64
	for {
		rows, err := list(ctx, lastID, copyBatchSize)
		if err != nil {
			return fmt.Errorf("failed to copy %s: %w", name, err)
		}
		if len(rows) == 0 {
			return nil
		}
		if err := insert(ctx, rows); err != nil {
			return fmt.Errorf("failed to copy %s: %w", name, err)
		}
		lastID = rowID(rows[len(rows)-1])
		task.AppendLog(ctx, "Copied %s: %d records (through id=%d)", name, len(rows), lastID)
		if len(rows) < copyBatchSize {
			return nil
		}
	}
}
