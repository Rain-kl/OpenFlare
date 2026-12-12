// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/logschema"

	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// cleanupTestModels lists the tables used by log retention.
func cleanupTestModels() []any {
	return []any{
		&model.SystemConfig{},
		&analyticsmodel.UserAccessLog{},
		&analyticsmodel.NodeAccessLog{},
		&analyticsmodel.RequestSecurityEvent{},
		&analyticsmodel.RequestDetail{},
		&analyticsmodel.NodeMetricSnapshot{},
		&analyticsmodel.NodePingRecord{},
		&analyticsmodel.NetworkQualitySample{},
		&analyticsmodel.DNSMetricSnapshot{},
		&analyticsmodel.ComputeMetricSnapshot{},
	}
}

// newCleanupTestDB 构造内存 sqlite 库并注入 db.DB（CleanupExpired 经 Active → buildStore 使用）。
func newCleanupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:logstore-cleanup-%d?mode=memory&cache=shared", atomic.AddInt64(&testGormStoreSeq, 1))
	gdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := gdb.AutoMigrate(cleanupTestModels()...); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	if err := gdb.Create([]model.SystemConfig{
		{Key: logMigrationKey},
		{Key: logDatabaseKey, Value: dbNameSQLite},
	}).Error; err != nil {
		t.Fatalf("seed log database config: %v", err)
	}
	logschema.InstallHourSchema(t, gdb)
	db.SetDB(gdb)
	t.Cleanup(func() { db.SetDB(nil) })
	return gdb
}

func TestAccessReceiptCleanup(t *testing.T) {
	gdb := newCleanupTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	old := AccessDelivery{NodeID: "expired", BatchID: strings.Repeat("1", 32), Digest: strings.Repeat("2", 64), ItemCount: 1, IssuedAt: now.Add(-receiptRetention - time.Second).Unix()}
	fresh, unknown := old, old
	fresh.NodeID = "current"
	fresh.IssuedAt = now.Add(-receiptRetention).Unix()
	unknown.NodeID = "pending"
	ids := "[1]"
	require.NoError(t, gdb.Create([]accessReceipt{{AccessDelivery: old}, {AccessDelivery: fresh}, {AccessDelivery: unknown, PendingIDs: &ids}}).Error)
	require.NoError(t, pruneAccessReceipts(ctx, now))
	_, err := AccessDeliveryCommitted(ctx, old)
	require.ErrorIs(t, err, ErrDeliveryExpired)
	confirmed, err := AccessDeliveryCommitted(ctx, fresh)
	require.NoError(t, err)
	require.True(t, confirmed)
	_, err = AccessDeliveryCommitted(ctx, unknown)
	require.ErrorIs(t, err, ErrRequestCommitUnknown)
}

func TestCleanupExpiredDetailsRetainsLiveRowsAndParent(t *testing.T) {
	ResetForTest()
	defer ResetForTest()
	gdb := newCleanupTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	require.NoError(t, gdb.Create(&analyticsmodel.NodeAccessLog{ID: 41, NodeID: "edge", LoggedAt: now.Add(-time.Hour)}).Error)
	require.NoError(t, gdb.Create([]analyticsmodel.RequestDetail{
		{AccessLogID: 41, LoggedAt: now.Add(-time.Hour), ExpiresAtUnixUs: now.Add(-time.Minute).UnixMicro()},
		{AccessLogID: 42, LoggedAt: now.Add(-time.Hour), ExpiresAtUnixUs: now.Add(time.Hour).UnixMicro()},
	}).Error)
	for _, want := range []int64{1, 0} {
		summary, err := CleanupExpired(ctx)
		require.NoError(t, err)
		require.Equal(t, want, summary.Deleted)
		require.Contains(t, summary.Tables, "request_details")
	}
	var remaining []analyticsmodel.RequestDetail
	require.NoError(t, gdb.Find(&remaining).Error)
	require.Len(t, remaining, 1)
	require.EqualValues(t, 42, remaining[0].AccessLogID)
	var n int64
	require.NoError(t, gdb.Model(&analyticsmodel.NodeAccessLog{}).Where("id=?", 41).Count(&n).Error)
	require.EqualValues(t, 1, n)
}

// TestCleanupExpiredSQLite 验证 sqlite 激活库的过期日志清理：
// 注入 log_retention_days_sqlite=30，40 天前的 4 表记录被删、昨天的保留。
func TestCleanupExpiredSQLite(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		switch key {
		case logDatabaseKey:
			return "sqlite", nil
		case model.ConfigKeyLogRetentionDaysSQLite:
			return "30", nil
		case model.ConfigKeyMetricRetentionDays:
			return "3", nil
		}
		return "", nil
	})
	defer ResetForTest()

	gdb := newCleanupTestDB(t)
	ctx := context.Background()
	old := time.Now().AddDate(0, 0, -40).UTC()
	recent := time.Now().AddDate(0, 0, -1).UTC()

	if err := gdb.Create([]analyticsmodel.NodeAccessLog{
		{ID: 1, NodeID: "n1", LoggedAt: old, RemoteAddr: "1.1.1.1"},
		{ID: 2, NodeID: "n1", LoggedAt: recent, RemoteAddr: "2.2.2.2"},
	}).Error; err != nil {
		t.Fatalf("seed node access logs: %v", err)
	}
	if err := gdb.Create([]analyticsmodel.NodeMetricSnapshot{
		{ID: 1, NodeID: "n1", CapturedAt: old},
		{ID: 2, NodeID: "n1", CapturedAt: recent},
	}).Error; err != nil {
		t.Fatalf("seed metric snapshots: %v", err)
	}
	if err := gdb.Create([]analyticsmodel.NetworkQualitySample{
		{ID: 1, NodeID: "n1", ClientASN: 13335, Source: "tcp_passive", SampleCount: 10, CapturedAt: old, CreatedAt: old},
		{ID: 2, NodeID: "n1", ClientASN: 13335, Source: "tcp_passive", SampleCount: 10, CapturedAt: recent, CreatedAt: recent},
	}).Error; err != nil {
		t.Fatalf("seed network quality samples: %v", err)
	}
	if err := gdb.Create([]analyticsmodel.DNSMetricSnapshot{
		{ID: 1, InstanceID: "dns-1", QueriesTotal: 100, CapturedAt: old, CreatedAt: old},
		{ID: 2, InstanceID: "dns-1", QueriesTotal: 200, CapturedAt: recent, CreatedAt: recent},
	}).Error; err != nil {
		t.Fatalf("seed dns metric snapshots: %v", err)
	}

	if err := gdb.Create([]analyticsmodel.ComputeMetricSnapshot{
		{ID: 1, ProjectID: 1, NodeID: "n1", CapturedAt: old},
		{ID: 2, ProjectID: 1, NodeID: "n1", CapturedAt: recent},
	}).Error; err != nil {
		t.Fatalf("seed compute metric snapshots: %v", err)
	}

	if err := gdb.Create([]analyticsmodel.UserAccessLog{
		{ID: 1, UserID: 1, CreatedAt: old},
		{ID: 2, UserID: 1, CreatedAt: recent},
	}).Error; err != nil {
		t.Fatalf("seed user access logs: %v", err)
	}

	summary, err := CleanupExpired(ctx)
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if summary.ActiveDatabase != "sqlite" {
		t.Fatalf("ActiveDatabase = %q, want sqlite", summary.ActiveDatabase)
	}
	if summary.RetentionDays != 30 {
		t.Fatalf("RetentionDays = %d, want 30", summary.RetentionDays)
	}
	if summary.MetricRetentionDays != 3 {
		t.Fatalf("MetricRetentionDays = %d, want 3", summary.MetricRetentionDays)
	}
	if summary.Deleted != 6 {
		t.Fatalf("Deleted = %d, want 6", summary.Deleted)
	}

	assertCount := func(m any, want int64, label string) {
		t.Helper()
		var n int64
		if err := gdb.Model(m).Count(&n).Error; err != nil {
			t.Fatalf("count %s: %v", label, err)
		}
		if n != want {
			t.Fatalf("%s count = %d, want %d", label, n, want)
		}
	}
	assertCount(&analyticsmodel.NodeAccessLog{}, 1, "node_access_logs")
	assertCount(&analyticsmodel.UserAccessLog{}, 1, "user_access_logs")
	assertCount(&analyticsmodel.NodeMetricSnapshot{}, 1, "metric_snapshots")
	assertCount(&analyticsmodel.NetworkQualitySample{}, 1, "network_quality_samples")
	assertCount(&analyticsmodel.DNSMetricSnapshot{}, 1, "dns_metric_snapshots")
	assertCount(&analyticsmodel.ComputeMetricSnapshot{}, 1, "compute_metric_snapshots")

	var kept analyticsmodel.NodeAccessLog
	if err := gdb.First(&kept).Error; err != nil {
		t.Fatalf("recent node access log missing: %v", err)
	}
	if kept.ID != 2 {
		t.Fatalf("kept log ID = %d, want 2 (recent)", kept.ID)
	}
}

// TestCleanupExpiredMetricShortRetention 回归：性能指标（CPU/内存/磁盘/网络）按三库共用
// 的短留存（默认 3 天）清理，与访问日志保留天数（log_retention_days_*）解耦。
// 10 天前的指标快照被删（> 3 天），同日期的访问日志保留（< 30 天）。
func TestCleanupExpiredMetricShortRetention(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		switch key {
		case logDatabaseKey:
			return "sqlite", nil
		case model.ConfigKeyLogRetentionDaysSQLite:
			return "30", nil
		case model.ConfigKeyMetricRetentionDays:
			return "3", nil
		}
		return "", nil
	})
	defer ResetForTest()

	gdb := newCleanupTestDB(t)
	ctx := context.Background()
	mid := time.Now().AddDate(0, 0, -10).UTC() // 10 天前：超指标留存、未超日志留存

	if err := gdb.Create(&analyticsmodel.NodeAccessLog{ID: 1, NodeID: "n1", LoggedAt: mid, RemoteAddr: "1.1.1.1"}).Error; err != nil {
		t.Fatalf("seed node access log: %v", err)
	}
	if err := gdb.Create(&analyticsmodel.NodeMetricSnapshot{ID: 1, NodeID: "n1", CapturedAt: mid}).Error; err != nil {
		t.Fatalf("seed metric snapshot: %v", err)
	}

	summary, err := CleanupExpired(ctx)
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if summary.RetentionDays != 30 || summary.MetricRetentionDays != 3 {
		t.Fatalf("retention = (%d, %d), want (30, 3)", summary.RetentionDays, summary.MetricRetentionDays)
	}

	var accessCount, metricCount int64
	if err := gdb.Model(&analyticsmodel.NodeAccessLog{}).Count(&accessCount).Error; err != nil {
		t.Fatalf("count access logs: %v", err)
	}
	if err := gdb.Model(&analyticsmodel.NodeMetricSnapshot{}).Count(&metricCount).Error; err != nil {
		t.Fatalf("count metric snapshots: %v", err)
	}
	if accessCount != 1 {
		t.Fatalf("node_access_logs count = %d, want 1 (10 天在 30 天日志留存内)", accessCount)
	}
	if metricCount != 0 {
		t.Fatalf("metric_snapshots count = %d, want 0 (10 天超 3 天指标留存)", metricCount)
	}
}

// TestMetricRetentionDays 覆盖性能指标保留天数读取：合法值、非法值回退默认 3。
func TestMetricRetentionDays(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		switch key {
		case model.ConfigKeyMetricRetentionDays:
			return "5", nil
		}
		return "", nil
	})
	if got := metricRetentionDays(context.Background()); got != 5 {
		t.Fatalf("metricRetentionDays = %d, want 5", got)
	}

	// 非法值（非数字/<=0）回退默认 3。
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		switch key {
		case model.ConfigKeyMetricRetentionDays:
			return "abc", nil
		}
		return "", nil
	})
	if got := metricRetentionDays(context.Background()); got != defaultMetricRetentionDays {
		t.Fatalf("metricRetentionDays invalid value = %d, want %d", got, defaultMetricRetentionDays)
	}

	// reader 报错回退默认 3。
	SetConfigReader(func(_ context.Context, _ string) (string, error) {
		return "", fmt.Errorf("boom")
	})
	if got := metricRetentionDays(context.Background()); got != defaultMetricRetentionDays {
		t.Fatalf("metricRetentionDays reader error = %d, want %d", got, defaultMetricRetentionDays)
	}
}

// TestRetentionDaysForDatabase 覆盖保留天数读取：按激活库选 key、非法值回退默认 90。
func TestRetentionDaysForDatabase(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		switch key {
		case logDatabaseKey:
			return "sqlite", nil
		case model.ConfigKeyLogRetentionDaysSQLite:
			return "30", nil
		}
		return "", nil
	})
	if got := retentionDaysForDatabase(context.Background(), "sqlite"); got != 30 {
		t.Fatalf("retentionDaysForDatabase = %d, want 30", got)
	}

	// 非法值（非数字/<=0）回退默认 90。
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		switch key {
		case logDatabaseKey:
			return "postgres", nil
		case model.ConfigKeyLogRetentionDaysPostgres:
			return "abc", nil
		}
		return "", nil
	})
	if got := retentionDaysForDatabase(context.Background(), "postgres"); got != 90 {
		t.Fatalf("retentionDaysForDatabase invalid value = %d, want 90", got)
	}

	// reader 报错回退默认 90。
	SetConfigReader(func(_ context.Context, _ string) (string, error) {
		return "", fmt.Errorf("boom")
	})
	if got := retentionDaysForDatabase(context.Background(), "postgres"); got != 90 {
		t.Fatalf("retentionDaysForDatabase reader error = %d, want 90", got)
	}
}

// TestPartitionNameMonth 覆盖按月分区表名解析：合法命名返回所属月份，非法/其它表前缀返回 false。
func TestPartitionNameMonth(t *testing.T) {
	cases := []struct {
		table string
		name  string
		want  string // 期望 "YYYY-MM"；空串表示应解析失败
	}{
		{"of_node_access_logs", "of_node_access_logs_202608", "2026-08"},
		{"w_user_access_logs", "w_user_access_logs_202612", "2026-12"},
		{"of_node_access_logs", "w_user_access_logs_202608", ""},   // 其它表前缀
		{"of_node_access_logs", "of_node_access_logs_20268", ""},   // 位数不足
		{"of_node_access_logs", "of_node_access_logs_202613", ""},  // 非法月份
		{"of_node_access_logs", "of_node_access_logs_default", ""}, // 非数字后缀
	}
	for _, c := range cases {
		got, ok := partitionNameMonth(c.table, c.name)
		if c.want == "" {
			if ok {
				t.Fatalf("partitionNameMonth(%q, %q) ok = true, want false", c.table, c.name)
			}
			continue
		}
		if !ok || got.Format("2006-01") != c.want {
			t.Fatalf("partitionNameMonth(%q, %q) = %v, want %s", c.table, c.name, got, c.want)
		}
	}
}

// TestDropExpiredPartitionsSQLiteNoop 验证 SQLite 下 DropExpiredPartitions 为 no-op：
// 直接返回 nil、不触碰任何分区 SQL（SQLite 无分区），数据不受影响。
func TestDropExpiredPartitionsSQLiteNoop(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		if key == logDatabaseKey {
			return "sqlite", nil
		}
		return "", nil
	})
	defer ResetForTest()

	gdb := newCleanupTestDB(t)
	ctx := context.Background()
	if err := gdb.Create(&analyticsmodel.NodeAccessLog{ID: 1, NodeID: "n1", LoggedAt: time.Now().AddDate(0, 0, -100).UTC(), RemoteAddr: "1.1.1.1"}).Error; err != nil {
		t.Fatalf("seed node access log: %v", err)
	}

	store := newGormStore(gdb)
	if err := store.DropExpiredPartitions(ctx, time.Now().AddDate(0, 0, -90)); err != nil {
		t.Fatalf("DropExpiredPartitions on sqlite: %v", err)
	}

	var n int64
	if err := gdb.Model(&analyticsmodel.NodeAccessLog{}).Count(&n).Error; err != nil {
		t.Fatalf("count node access logs: %v", err)
	}
	if n != 1 {
		t.Fatalf("node access log count = %d, want 1（no-op 不应删除任何行）", n)
	}
}
