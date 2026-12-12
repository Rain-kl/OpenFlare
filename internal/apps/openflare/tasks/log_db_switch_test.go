// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/logschema"
)

var logDBSwitchDBSeq int64

// newLogDBSwitchDB 构造内存 sqlite 库（含日志表与系统配置表）。
func newLogDBSwitchDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:log-db-switch-%d?mode=memory&cache=shared", atomic.AddInt64(&logDBSwitchDBSeq, 1))
	gdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, gdb.AutoMigrate(
		&model.SystemConfig{},
		&analyticsmodel.NodeAccessLog{},
		&analyticsmodel.RequestSecurityEvent{},
		&analyticsmodel.RequestDetail{},
		&analyticsmodel.NodeMetricSnapshot{},
		&analyticsmodel.NodePingRecord{},
		&analyticsmodel.NetworkQualitySample{},
		&analyticsmodel.DNSMetricSnapshot{},
		&analyticsmodel.ComputeMetricSnapshot{},
		&analyticsmodel.UserAccessLog{},
	))
	logschema.InstallHourSchema(t, gdb)
	return gdb
}

// TestCopyAccessLogsPreservesIDs sqlite→sqlite 模拟：源 store 3 条，目标空库，
// copyAccessLogs 后 ID 保留、数量一致。
func TestCopyAccessLogsPreservesIDs(t *testing.T) {
	oldDB, oldCH := config.Config.Database.Enabled, config.Config.ClickHouse.Enabled
	config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
	t.Cleanup(func() {
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = oldDB, oldCH
	})
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	ctx := context.Background()
	srcDB := newLogDBSwitchDB(t)
	dstDB := newLogDBSwitchDB(t)

	db.SetDB(srcDB)
	src, err := logstore.Active(ctx) // 无 reader 时按 seed 规则解析为 sqlite
	require.NoError(t, err)
	db.SetDB(dstDB)
	dst, err := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, err)
	t.Cleanup(func() { db.SetDB(nil) })

	now := time.Now().UTC()
	rows := []analyticsmodel.NodeAccessLog{
		{ID: 101, NodeID: "n1", LoggedAt: now, RemoteAddr: "1.1.1.1", Host: "a.example.com", Path: "/"},
		{ID: 202, NodeID: "n2", LoggedAt: now, RemoteAddr: "2.2.2.2", Host: "b.example.com", Path: "/x"},
		{ID: 303, NodeID: "n1", LoggedAt: now, RemoteAddr: "3.3.3.3", Host: "c.example.com", Path: "/y"},
	}
	require.NoError(t, srcDB.Create(&rows).Error)
	require.NoError(t, logstore.BeginMigration(ctx))

	require.NoError(t, copyAccessLogs(ctx, src, dst))

	var got []analyticsmodel.NodeAccessLog
	require.NoError(t, dstDB.Order("id ASC").Find(&got).Error)
	require.Len(t, got, 3)
	for i, wantID := range []uint64{101, 202, 303} {
		assert.Equal(t, wantID, got[i].ID, "row %d id preserved", i)
	}
	assert.Equal(t, "n1", got[0].NodeID)
	assert.Equal(t, "n2", got[1].NodeID)
	assert.Equal(t, "n1", got[2].NodeID)
	assert.Equal(t, "1.1.1.1", got[0].RemoteAddr)

	// 源库保持不变。
	var srcCount int64
	require.NoError(t, srcDB.Model(&analyticsmodel.NodeAccessLog{}).Count(&srcCount).Error)
	assert.Equal(t, int64(3), srcCount)
}

// TestCopyUserAccessLogsPreservesIDs sqlite→sqlite 模拟：源库用户访问日志按 id 升序
// 复制到目标库，ID 保留、数量一致，且源库保持不变。
func TestCopyUserAccessLogsPreservesIDs(t *testing.T) {
	oldDB, oldCH := config.Config.Database.Enabled, config.Config.ClickHouse.Enabled
	config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
	t.Cleanup(func() {
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = oldDB, oldCH
	})
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	ctx := context.Background()
	srcDB := newLogDBSwitchDB(t)
	dstDB := newLogDBSwitchDB(t)

	db.SetDB(srcDB)
	src, err := logstore.Active(ctx)
	require.NoError(t, err)
	db.SetDB(dstDB)
	dst, err := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, err)
	t.Cleanup(func() { db.SetDB(nil) })

	now := time.Now().UTC()
	rows := []analyticsmodel.UserAccessLog{
		{ID: 11, UserID: 1, Path: "/a", CreatedAt: now},
		{ID: 22, UserID: 2, Path: "/b", CreatedAt: now.Add(time.Second)},
		{ID: 33, UserID: 1, Path: "/c", CreatedAt: now.Add(2 * time.Second)},
	}
	require.NoError(t, src.UserAccessLogs.BatchInsert(ctx, rows))

	require.NoError(t, copyUserAccessLogs(ctx, src, dst))

	var got []analyticsmodel.UserAccessLog
	require.NoError(t, dstDB.Order("id ASC").Find(&got).Error)
	require.Len(t, got, 3)
	for i, wantID := range []uint64{11, 22, 33} {
		assert.Equal(t, wantID, got[i].ID, "row %d id preserved", i)
	}

	var srcCount int64
	require.NoError(t, srcDB.Model(&analyticsmodel.UserAccessLog{}).Count(&srcCount).Error)
	assert.Equal(t, int64(3), srcCount)
}

// TestClearTargetLogTablesClearsUserAccessLogs 验证清空目标包含用户访问日志表
// （6 张日志表之一），迁移「覆盖目标库已有日志」幂等前提成立。
func TestClearTargetLogTablesClearsUserAccessLogs(t *testing.T) {
	oldDB, oldCH := config.Config.Database.Enabled, config.Config.ClickHouse.Enabled
	config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
	t.Cleanup(func() {
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = oldDB, oldCH
	})
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	ctx := context.Background()
	dstDB := newLogDBSwitchDB(t)
	db.SetDB(dstDB)
	t.Cleanup(func() { db.SetDB(nil) })
	dst, err := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, err)

	now := time.Now().UTC()
	require.NoError(t, dst.UserAccessLogs.BatchInsert(ctx, []analyticsmodel.UserAccessLog{
		{ID: 1, UserID: 1, Path: "/a", CreatedAt: now},
		{ID: 2, UserID: 2, Path: "/b", CreatedAt: now},
	}))

	require.NoError(t, clearTargetLogTables(ctx, dst))

	var count int64
	require.NoError(t, dstDB.Model(&analyticsmodel.UserAccessLog{}).Count(&count).Error)
	assert.Zero(t, count, "用户访问日志应被清空")
}

// TestClearTargetLogTablesDuringMigration 回归：冻结标记置位后，BuildForMigration 构造的
// 目标 store 必须放行用户访问日志清空/写入。skipFreeze 未传播到 UserAccessLogs store 时
// DeleteAll 会误报 ErrMigrating，导致真实切换任务在清空目标库阶段失败。
func TestClearTargetLogTablesDuringMigration(t *testing.T) {
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	gdb := newLogDBSwitchDB(t)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := context.Background()

	logstore.SetConfigReader(func(ctx context.Context, key string) (string, error) {
		cfg, err := settings.GetSystemConfigByKey(ctx, key)
		if err != nil {
			return "", err
		}
		return cfg.Value, nil
	})

	// 预置目标库已有日志（迁移「覆盖目标库已有日志」幂等前提）。
	now := time.Now().UTC()
	require.NoError(t, gdb.Create(&analyticsmodel.UserAccessLog{ID: 1, UserID: 1, Path: "/a", CreatedAt: now}).Error)

	// 冻结标记置位（与真实任务 Execute 流程一致）。
	require.NoError(t, logstore.BeginMigration(ctx))
	t.Cleanup(func() { _ = finishMigration(ctx, "") })
	require.True(t, logstore.Migrating(ctx))

	dst, err := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, err)

	require.NoError(t, clearTargetLogTables(ctx, dst), "迁移冻结期间目标库清空必须放行")

	var count int64
	require.NoError(t, gdb.Model(&analyticsmodel.UserAccessLog{}).Count(&count).Error)
	assert.Zero(t, count, "用户访问日志应被清空")
}

// TestValidateSwitch 各非法组合报错。
func TestValidateSwitch(t *testing.T) {
	oldDB, oldCH := config.Config.Database.Enabled, config.Config.ClickHouse.Enabled
	t.Cleanup(func() {
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = oldDB, oldCH
	})

	gdb := newLogDBSwitchDB(t)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := context.Background()
	setLogDB := func(v string) {
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, v))
	}

	t.Run("same target rejected", func(t *testing.T) {
		setLogDB("sqlite")
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
		err := validateSwitch(ctx, "sqlite")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "already active")
	})
	t.Run("clickhouse disabled rejected", func(t *testing.T) {
		setLogDB("sqlite")
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
		err := validateSwitch(ctx, "clickhouse")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ClickHouse is disabled")
	})
	t.Run("postgres requires main db enabled", func(t *testing.T) {
		setLogDB("sqlite")
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
		err := validateSwitch(ctx, "postgres")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "PostgreSQL is disabled")
	})
	t.Run("sqlite rejected when main db is postgres", func(t *testing.T) {
		setLogDB("postgres")
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = true, false
		err := validateSwitch(ctx, "sqlite")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SQLite")
	})
	t.Run("valid postgres migration", func(t *testing.T) {
		setLogDB("sqlite")
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = true, false
		require.NoError(t, validateSwitch(ctx, "postgres"))
	})
}

// TestLogDBSwitchValidatePayload 参数归一化与非法值拒绝。
func TestLogDBSwitchValidatePayload(t *testing.T) {
	h := &LogDBSwitchHandler{}
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{name: "postgresql normalized", in: `{"target":"postgresql"}`, want: "postgres", ok: true},
		{name: "sqlite3 normalized", in: `{"target":"sqlite3"}`, want: "sqlite", ok: true},
		{name: "ch normalized", in: `{"target":"ch"}`, want: "clickhouse", ok: true},
		{name: "postgres passthrough", in: `{"target":"postgres"}`, want: "postgres", ok: true},
		{name: "invalid target", in: `{"target":"mysql"}`, ok: false},
		{name: "malformed json", in: `not-json`, ok: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := h.ValidatePayload([]byte(c.in))
			if !c.ok {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			var p logDBSwitchPayload
			require.NoError(t, json.Unmarshal(out, &p))
			assert.Equal(t, c.want, p.Target)
		})
	}
}

func TestExecuteFailureClearsMigrationFlag(t *testing.T) {
	oldCH := config.Config.ClickHouse.Enabled
	config.Config.ClickHouse.Enabled = true
	t.Cleanup(func() { config.Config.ClickHouse.Enabled = oldCH })
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	gdb := newLogDBSwitchDB(t)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := context.Background()
	// An unsupported source value fails after the migration marker is acquired.
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, "invalid"))
	_, err := (&LogDBSwitchHandler{}).Execute(ctx, []byte(`{"target":"clickhouse"}`))
	require.ErrorContains(t, err, "unsupported log database")

	cfg, err := settings.GetAdminSystemConfigByKey(ctx, model.ConfigKeyLogDBMigration)
	require.NoError(t, err)
	assert.Empty(t, cfg.Value)
}

func TestLogDBSwitchPreservesPendingDetails(t *testing.T) {
	logstore.ResetForTest()
	t.Cleanup(logstore.ResetForTest)
	gdb := newLogDBSwitchDB(t)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := t.Context()
	item := analyticsmodel.RequestDetail{AccessLogID: 51, LoggedAt: time.Now().UTC(), ExpiresAtUnixUs: time.Now().Add(time.Hour).UnixMicro()}
	require.NoError(t, gdb.Create(&item).Error)
	err := copyFrozenLogs(ctx, targetSQLite, targetClickHouse)
	require.ErrorIs(t, err, logstore.ErrRequestDetailsPending)
	require.ErrorContains(t, err, "source")
	require.ErrorContains(t, err, "live=true, expired=false")
	target, err := logstore.BuildForMigration(ctx, targetSQLite)
	require.NoError(t, err)
	err = checkSwitchDetails(ctx, target.AccessLogs, true)
	require.ErrorContains(t, err, "select a clean migrated target")
	require.NotContains(t, err.Error(), "wait")
	require.NoError(t, gdb.Model(&item).UpdateColumn("expires_at_unix_us", time.Now().Add(-time.Minute).UnixMicro()).Error)
	err = checkSwitchDetails(ctx, target.AccessLogs, true)
	require.ErrorContains(t, err, "live=false, expired=true")
	require.ErrorContains(t, err, "select a clean migrated target")
	var count int64
	require.NoError(t, gdb.Model(&analyticsmodel.RequestDetail{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestLogDBSwitchStopsBeforeCopyingSubMicrosecondAudit(t *testing.T) {
	oldDB, oldCH := config.Config.Database.Enabled, config.Config.ClickHouse.Enabled
	config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, true
	t.Cleanup(func() { config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = oldDB, oldCH })
	logstore.ResetForTest()
	t.Cleanup(logstore.ResetForTest)
	gdb := newLogDBSwitchDB(t)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, targetSQLite))
	old := analyticsmodel.UserAccessLog{ID: 101, CreatedAt: time.Date(2026, 12, 11, 1, 2, 3, 123456789, time.UTC)}
	require.NoError(t, gdb.Create(&old).Error)

	_, err := (&LogDBSwitchHandler{}).Execute(ctx, []byte(`{"target":"clickhouse"}`))
	require.ErrorContains(t, err, "audit time for id 101 cannot be copied to ClickHouse without loss")
	source, err := currentLogDatabase(ctx)
	require.NoError(t, err)
	require.Equal(t, targetSQLite, source)
	flag, err := settings.GetAdminSystemConfigByKey(ctx, model.ConfigKeyLogDBMigration)
	require.NoError(t, err)
	require.Empty(t, flag.Value)
}

func TestMigrationMarkerObservableThroughCache(t *testing.T) {
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	gdb := newLogDBSwitchDB(t)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := context.Background()

	// 按 bootstrap 同款注入 repository 读取，走 RAM 缓存路径。
	logstore.SetConfigReader(func(ctx context.Context, key string) (string, error) {
		cfg, err := settings.GetSystemConfigByKey(ctx, key)
		if err != nil {
			return "", err
		}
		return cfg.Value, nil
	})

	// FRESH DB：行缺失 → fail-open false。
	assert.False(t, logstore.Migrating(ctx))

	require.NoError(t, logstore.BeginMigration(ctx))
	refreshLogDatabaseConfig(ctx, model.ConfigKeyLogDBMigration)
	assert.True(t, logstore.Migrating(ctx), "置位后缓存路径必须立即观察到 migrating")

	require.NoError(t, finishMigration(ctx, ""))
	assert.False(t, logstore.Migrating(ctx), "清除后缓存路径必须立即观察到非 migrating")
}

func TestFinishMigrationRefreshesCachedConfig(t *testing.T) {
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	gdb := newLogDBSwitchDB(t)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := context.Background()

	logstore.SetConfigReader(func(ctx context.Context, key string) (string, error) {
		cfg, err := settings.GetSystemConfigByKey(ctx, key)
		if err != nil {
			return "", err
		}
		return cfg.Value, nil
	})

	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, "sqlite"))
	active, err := logstore.ActiveDatabase(ctx)
	require.NoError(t, err)
	assert.Equal(t, "sqlite", active) // 预热缓存

	require.NoError(t, logstore.BeginMigration(ctx))
	require.NoError(t, finishMigration(ctx, "postgres"))

	active, err = logstore.ActiveDatabase(ctx)
	require.NoError(t, err)
	assert.Equal(t, "postgres", active, "翻转后缓存路径必须立即反映新库")
	cfg, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyLogDatabase)
	require.NoError(t, err)
	assert.Equal(t, "postgres", cfg.Value)
}

func TestCopyAndClearNetworkQualitySamplesPreservesIDs(t *testing.T) {
	oldDB, oldCH := config.Config.Database.Enabled, config.Config.ClickHouse.Enabled
	config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
	t.Cleanup(func() {
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = oldDB, oldCH
	})
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	ctx := context.Background()
	srcDB := newLogDBSwitchDB(t)
	dstDB := newLogDBSwitchDB(t)

	db.SetDB(srcDB)
	src, err := logstore.Active(ctx)
	require.NoError(t, err)
	db.SetDB(dstDB)
	dst, err := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, err)
	t.Cleanup(func() { db.SetDB(nil) })

	now := time.Now().UTC()
	lat := 31.2304
	lon := 121.4737
	rows := []analyticsmodel.NetworkQualitySample{
		{
			ID: 701, NodeID: "n1", NodeASN: 13335, ClientASN: 4134, ClientCountry: "CN",
			ClientRegion: "CN-SH", IPFamily: "ipv4", StatsVersion: 2, Source: "tcp_passive",
			SampleCount: 12, RTTMinMs: 28, RTTP50Ms: 35, RTTP95Ms: 60,
			RTTHist: "v1:AQE=", PrefixSketch: "v1:AAECAwQFBgc=", DistinctPrefixCount: 3,
			ClientLat: &lat, ClientLon: &lon, GeoAccuracyKm: 20, GeoSource: "city",
			CapturedAt: now, CreatedAt: now,
		},
		{
			ID: 702, NodeID: "n2", NodeASN: 174, ClientASN: 4809, ClientCountry: "CN",
			ClientRegion: "CN-GD", IPFamily: "ipv6", StatsVersion: 2, Source: "traceroute",
			SampleCount: 3, RTTMinMs: 40, RTTP50Ms: 42, RTTP95Ms: 45, HopCount: 11,
			CapturedAt: now, CreatedAt: now,
		},
	}
	require.NoError(t, src.Observability.BatchInsertNetworkQualitySamples(ctx, rows))
	require.NoError(t, dst.Observability.BatchInsertNetworkQualitySamples(ctx, []analyticsmodel.NetworkQualitySample{
		{ID: 999, NodeID: "stale", Source: "tcp_passive", SampleCount: 1, CapturedAt: now, CreatedAt: now},
	}))

	require.NoError(t, clearTargetLogTables(ctx, dst))
	require.NoError(t, copyObservability(ctx, src, dst))

	var got []analyticsmodel.NetworkQualitySample
	require.NoError(t, dstDB.Order("id ASC").Find(&got).Error)
	require.Len(t, got, 2)
	assert.Equal(t, uint64(701), got[0].ID)
	assert.Equal(t, uint32(4134), got[0].ClientASN)
	assert.Equal(t, "CN-SH", got[0].ClientRegion)
	assert.Equal(t, "ipv4", got[0].IPFamily)
	assert.Equal(t, int32(2), got[0].StatsVersion)
	assert.Equal(t, "v1:AQE=", got[0].RTTHist)
	assert.Equal(t, int32(3), got[0].DistinctPrefixCount)
	require.NotNil(t, got[0].ClientLat)
	assert.InDelta(t, lat, *got[0].ClientLat, 1e-6)
	assert.Equal(t, uint64(702), got[1].ID)
	assert.Equal(t, "ipv6", got[1].IPFamily)
	assert.Equal(t, int32(11), got[1].HopCount)
}

func TestCopyAndClearDNSMetricSnapshotsPreservesIDs(t *testing.T) {
	oldDB, oldCH := config.Config.Database.Enabled, config.Config.ClickHouse.Enabled
	config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = false, false
	t.Cleanup(func() {
		config.Config.Database.Enabled, config.Config.ClickHouse.Enabled = oldDB, oldCH
	})
	logstore.ResetForTest()
	defer logstore.ResetForTest()

	ctx := context.Background()
	srcDB := newLogDBSwitchDB(t)
	dstDB := newLogDBSwitchDB(t)

	db.SetDB(srcDB)
	src, err := logstore.Active(ctx)
	require.NoError(t, err)
	db.SetDB(dstDB)
	dst, err := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, err)
	t.Cleanup(func() { db.SetDB(nil) })

	now := time.Now().UTC().Truncate(time.Second)
	rows := []analyticsmodel.DNSMetricSnapshot{
		{
			ID:                 801,
			InstanceID:         "dns-embedded",
			CapturedAt:         now.Add(-2 * time.Minute),
			QueriesTotal:       1500,
			QueriesSuccess:     1490,
			QueriesNXDomain:    7,
			QueriesServFail:    2,
			QueriesRateLimited: 1,
			QPS:                150.5,
			LatencyP50Ms:       0.45,
			LatencyP95Ms:       1.2,
			LatencyP99Ms:       2.6,
			CacheHitRatio:      0.91,
			SnapshotVersion:    12,
			CPUUsagePercent:    3.4,
			MemoryUsagePercent: 1.5,
			CreatedAt:          now.Add(-2 * time.Minute),
		},
		{
			ID:                 802,
			InstanceID:         "dns-hk-01",
			CapturedAt:         now.Add(-1 * time.Minute),
			QueriesTotal:       4200,
			QueriesSuccess:     4190,
			QueriesNXDomain:    10,
			QueriesServFail:    0,
			QueriesRateLimited: 0,
			QPS:                420.0,
			LatencyP50Ms:       0.32,
			LatencyP95Ms:       0.95,
			LatencyP99Ms:       1.9,
			CacheHitRatio:      0.96,
			SnapshotVersion:    13,
			CPUUsagePercent:    6.8,
			MemoryUsagePercent: 2.2,
			CreatedAt:          now.Add(-1 * time.Minute),
		},
	}
	require.NoError(t, src.Observability.BatchInsertDNSMetricSnapshots(ctx, rows))
	require.NoError(t, dst.Observability.BatchInsertDNSMetricSnapshots(ctx, []analyticsmodel.DNSMetricSnapshot{
		{ID: 999, InstanceID: "stale-dns", CapturedAt: now, CreatedAt: now},
	}))

	require.NoError(t, clearTargetLogTables(ctx, dst))
	require.NoError(t, copyObservability(ctx, src, dst))

	var got []analyticsmodel.DNSMetricSnapshot
	require.NoError(t, dstDB.Order("id ASC").Find(&got).Error)
	require.Len(t, got, 2)
	assert.Equal(t, uint64(801), got[0].ID)
	assert.Equal(t, "dns-embedded", got[0].InstanceID)
	assert.Equal(t, uint64(1500), got[0].QueriesTotal)
	assert.InDelta(t, 0.91, got[0].CacheHitRatio, 1e-6)
	assert.Equal(t, uint64(802), got[1].ID)
	assert.Equal(t, "dns-hk-01", got[1].InstanceID)
	assert.Equal(t, uint64(13), got[1].SnapshotVersion)
}
