// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package status

import (
	"context"
	"errors"
	"sync"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/batchwriter"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// BatchWriterStatsProvider returns runtime queue metrics for asynchronous log batch writers.
type BatchWriterStatsProvider func() []batchwriter.Stats

var (
	batchStatsMu        sync.RWMutex
	batchStatsProviders []BatchWriterStatsProvider
)

// RegisterBatchWriterStatsProvider registers a stats source exposed on the admin log-database status endpoint.
func RegisterBatchWriterStatsProvider(provider BatchWriterStatsProvider) {
	if provider == nil {
		return
	}
	batchStatsMu.Lock()
	batchStatsProviders = append(batchStatsProviders, provider)
	batchStatsMu.Unlock()
}

// 日志库名取值（与 model 配置值、logstore provider 分支保持一致）。
const (
	logDBNamePostgres   = "postgres"
	logDBNameSQLite     = "sqlite"
	logDBNameClickHouse = "clickhouse"
)

// defaultLogRetentionDays 日志保留天数配置缺失时的兜底值（与 seed 默认一致）。
const defaultLogRetentionDays = 90

// LogDatabaseStatus 日志库状态。
type LogDatabaseStatus struct {
	ActiveDatabase   string                                     `json:"active_database"`
	Migration        string                                     `json:"migration"` // idle | migrating
	RetentionDays    map[string]int                             `json:"retention_days"`
	AvailableTargets []string                                   `json:"available_targets"`
	ClickHouse       *analyticsmodel.ClickHouseOperationalStats `json:"clickhouse,omitempty"`
}

// ReadLogDatabaseStatus returns the active log database backend, migration state, and retention configuration.
func ReadLogDatabaseStatus(ctx context.Context) (LogDatabaseStatus, error) {
	return getLogDatabaseStatus(ctx)
}

func getLogDatabaseStatus(ctx context.Context) (LogDatabaseStatus, error) {
	store, err := logstore.Active(ctx)
	if err != nil {
		return LogDatabaseStatus{}, newInternalError(errLogStorageInitFailed, err)
	}

	// 分支判定复用同一 store 实例的 ActiveDatabase，避免与 Active 解析之间出现 TOCTOU。
	activeDB, err := store.Status.ActiveDatabase(ctx)
	if err != nil {
		return LogDatabaseStatus{}, newInternalError(errLogDatabaseStatusFailed, err)
	}
	migration := "idle"
	if logstore.Migrating(ctx) {
		migration = "migrating"
	}

	out := LogDatabaseStatus{
		ActiveDatabase: activeDB,
		Migration:      migration,
		RetentionDays: map[string]int{
			logDBNamePostgres:   retentionOr(ctx, model.ConfigKeyLogRetentionDaysPostgres),
			logDBNameSQLite:     retentionOr(ctx, model.ConfigKeyLogRetentionDaysSQLite),
			logDBNameClickHouse: retentionOr(ctx, model.ConfigKeyLogRetentionDaysClickHouse),
		},
		AvailableTargets: availableTargets(activeDB),
	}

	if activeDB == logDBNameClickHouse {
		stats, err := store.Status.ClickHouseOperationalStats(ctx)
		if err != nil {
			logger.ErrorF(ctx, "Failed to get ClickHouse runtime metrics: %v", err)
		} else {
			stats.BatchWriters = collectBatchWriterStats()
			out.ClickHouse = stats
		}
	}
	return out, nil
}

// retentionOr 读取保留天数配置，缺失或非法时返回默认值。
func retentionOr(ctx context.Context, key string) int {
	v, err := settings.GetIntByKey(ctx, key)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.ErrorF(ctx, "Failed to read log retention configuration key=%s: %v", key, err)
		}
		return defaultLogRetentionDays
	}
	if v < 1 {
		return defaultLogRetentionDays
	}
	return v
}

// availableTargets 返回当前日志主库的合法迁移目标（复用调用方已解析的 active）：
// 当前为 clickhouse 时目标为主库（postgres/sqlite 按启动配置）；当前为主库时目标为 clickhouse（仅 CH 启用时）。
func availableTargets(active string) []string {
	if active == logDBNameClickHouse {
		if config.Config.Database.Enabled {
			return []string{logDBNamePostgres}
		}
		return []string{logDBNameSQLite}
	}
	if config.Config.ClickHouse.Enabled {
		return []string{logDBNameClickHouse}
	}
	return []string{}
}

func collectBatchWriterStats() []batchwriter.Stats {
	batchStatsMu.RLock()
	providers := append([]BatchWriterStatsProvider(nil), batchStatsProviders...)
	batchStatsMu.RUnlock()

	out := make([]batchwriter.Stats, 0, len(providers))
	for _, provider := range providers {
		if stats := provider(); len(stats) > 0 {
			out = append(out, stats...)
		}
	}
	return out
}
