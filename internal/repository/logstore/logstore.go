// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package logstore 提供日志/分析存储抽象：上层只面向本包接口，
// 禁止在 apps 层直接触碰 ClickHouse 驱动或 db.ChConn/db.ChDB。
package logstore

import (
	"context"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// ErrMigrating 表示日志数据库正在迁移，当前禁止写入。
var ErrMigrating = errors.New("log database is migrating, writes are disabled")

// ErrRequestCommitUnknown means that some evidence or request rows may already
// have committed. Reconcile identities before replaying, never retry blindly.
var ErrRequestCommitUnknown = errors.New("request commit requires reconciliation")

// logRows is the cursor shared by database/sql and the native ClickHouse driver.
type logRows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}

// AccessLogStore 节点访问日志（of_node_access_logs）。
type AccessLogStore interface {
	AssessmentWindow(context.Context, uint64, time.Time) (uint64, int64, error)
	AssessmentSources(context.Context, uint64, uint64, string, time.Time) ([]string, error)
	AssessmentRequestCounts(context.Context, []string, uint64, time.Time) (map[string]uint64, error)
	// AssessmentRequests reports truncation only if the extra lookahead row exists.
	AssessmentRequests(context.Context, []string, uint64, time.Time, bool) ([]analyticsmodel.NodeAccessLog, bool, error)
	IntelligenceTables(context.Context) ([]string, error)
	// Temporal evidence has its own identity and cannot change request totals or dispositions.
	BatchInsertTemporal(context.Context, []analyticsmodel.TemporalEvidence) error
	TemporalEvidence(context.Context, analyticsmodel.TemporalQuery) ([]analyticsmodel.TemporalEvidence, error)
	TemporalRange(context.Context) (time.Time, time.Time, error)

	// The caller must authorize a unique request before opening its attachment.
	OpenRequestDetail(ctx context.Context, parent *model.OpenFlareAccessLog) (*analyticsmodel.RequestProjection, error)
	BatchInsertRequestDetails(ctx context.Context, rows []analyticsmodel.RequestDetail) error
	DeleteExpiredRequestDetails(ctx context.Context, now time.Time) (int64, error)
	CheckRequestDetailsEmpty(ctx context.Context) error

	// RequestIDByEvent returns a lookup key only. Callers must reapply all
	// request filters and permissions; an event ID never confers access.
	RequestIDByEvent(ctx context.Context, eventID string) (string, error)
	// CheckAccessLogExport verifies raw paging keys before the separate hourly transfer.
	CheckAccessLogExport(ctx context.Context, now time.Time) error
	// BatchInsertNodeAccessLogs 为 batchwriter flush 目标：直接批量写入当前存储。
	BatchInsertNodeAccessLogs(ctx context.Context, rows []analyticsmodel.NodeAccessLog) error
	// ImportNodeAccessLogs copies existing raw details while frozen. It never feeds the hourly counter.
	ImportNodeAccessLogs(ctx context.Context, rows []analyticsmodel.NodeAccessLog) error

	List(ctx context.Context, query model.OpenFlareAccessLogQuery) ([]*model.OpenFlareAccessLog, error)
	Count(ctx context.Context, query model.OpenFlareAccessLogQuery) (int64, int64, int64, error)
	SiteObservations(ctx context.Context, until time.Time, limit int) ([]model.SiteObservations, error)
	SecurityIncidents(ctx context.Context, query model.IncidentQuery) ([]model.SecurityIncident, error)
	AttackEvents(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]model.OpenFlareAttackEvent, int64, error)
	RegionCounts(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareAccessLogRegionCount, error)
	BucketAggregates(ctx context.Context, filter model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogBucketAggregate, error)
	CountBuckets(ctx context.Context, filter model.OpenFlareAccessLogQuery, bucketSeconds int64) (int64, error)
	BucketDimensions(ctx context.Context, filter model.OpenFlareAccessLogQuery, column string, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogBucketDimension, error)
	IPAggregates(ctx context.Context, filter model.OpenFlareAccessLogQuery, exactRemoteAddr bool) ([]analyticsmodel.NodeAccessLogIPAggregate, error)
	ProfileRanks(ctx context.Context, filter model.OpenFlareAccessLogQuery, dimension string) ([]analyticsmodel.ProfileRank, error)
	IPSummaries(ctx context.Context, filter model.OpenFlareAccessLogQuery, recentSince time.Time) ([]analyticsmodel.NodeAccessLogIPSummary, error)
	CountIPSummaries(ctx context.Context, filter model.OpenFlareAccessLogQuery) (int64, error)
	WAFIPAggregates(ctx context.Context, filter model.OpenFlareAccessLogQuery) ([]analyticsmodel.NodeAccessLogWAFIPAggregate, error)
	IPTrend(ctx context.Context, filter model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogIPTrend, error)
	TrafficSummary(ctx context.Context, filter model.OpenFlareAccessLogQuery) (analyticsmodel.OpenFlareAccessLogTrafficSummary, error)
	CacheAnalytics(ctx context.Context, filter model.OpenFlareAccessLogQuery, limit int) (analyticsmodel.CacheAnalyticsReport, error)
	SiteTraffic(ctx context.Context, filter model.OpenFlareAccessLogQuery, bindings []analyticsmodel.OpenFlareAccessLogSiteBinding) ([]analyticsmodel.OpenFlareAccessLogSiteTraffic, error)
	ValueCounts(ctx context.Context, filter model.OpenFlareAccessLogQuery, column string, limit int) ([]analyticsmodel.OpenFlareAccessLogValueCount, error)
	NodeAggregates(ctx context.Context, filter model.OpenFlareAccessLogQuery) ([]analyticsmodel.OpenFlareAccessLogNodeAggregate, error)
	NodePerformanceBuckets(ctx context.Context, filter model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]analyticsmodel.NodeAccessLogPerformanceBucket, error)
	LatencyQuantiles(ctx context.Context, filter model.OpenFlareAccessLogQuery, bucketSeconds int64) (analyticsmodel.NodeAccessLogLatencyQuantiles, error)
	DeleteAll(ctx context.Context) (int64, error)
	DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error)
	DeleteByNodeBefore(ctx context.Context, nodeID string, before time.Time) (int64, error)
	// ListForMigration 按 id 升序分页读取（迁移复制用）。
	ListForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NodeAccessLog, error)
	// MigrationRange 返回源表 logged_at 的最小/最大值（空表返回零值），迁移预建分区用。
	MigrationRange(ctx context.Context) (from, to time.Time, err error)
	// EnsurePartitions 幂等预建 PG 分区（按月），覆盖 [from, to] 月份；CH/SQLite 为 no-op。
	// 目标为 PG 的迁移在复制前调用，避免历史数据写入报 "no partition of relation found"。
	EnsurePartitions(ctx context.Context, from, to time.Time) error
	// DropEmptyPartitions 幂等清理 PG 空分区表：删除 before 月份之前、且无任何数据的按月分区；
	// CH/SQLite 为 no-op（CH 分区随数据删除自动消失、SQLite 无分区）。
	DropEmptyPartitions(ctx context.Context, before time.Time) error
	// DropExpiredPartitions 直接删除完全过期的 PG 整月分区（候选为月份早于 cutoff 月的分区，
	// 删除前校验分区内无保留期内数据，避免时区偏移下误删；迁移冻结期间拒绝执行）；CH/SQLite 为 no-op。
	DropExpiredPartitions(ctx context.Context, cutoff time.Time) error
}

// ObservabilityStore 可观测表（metric snapshots / ping records / network quality samples）。
type ObservabilityStore interface {
	CheckObservabilityExport(context.Context) error
	// Frozen migration reads absolute facts by stable (node_id,UTC hour).
	// The legacy page is empty on engines which never had the old CH table.
	ListCapacityFacts(ctx context.Context, sinceHour int64, after *analyticsmodel.CapacityHourKey, limit int) ([]analyticsmodel.CapacityHour, error)
	ListLegacyCapacityFacts(ctx context.Context, sinceHour int64, after *analyticsmodel.CapacityHourKey, limit int) ([]analyticsmodel.CapacityHour, error)
	ReadCapacityHourInputs(ctx context.Context, nodeID string, hour time.Time) (*analyticsmodel.CapacityHour, error)
	BackfillCapacityHourInputs(ctx context.Context, nodeID string, hour time.Time) error
	PublishFrozenCapacityHours(ctx context.Context, touched []analyticsmodel.CapacityHourKey, revision int64) error
	ListPendingCapacityHours(ctx context.Context, sinceHour int64, after *analyticsmodel.CapacityHourKey, limit int) ([]analyticsmodel.CapacityHourKey, error)
	DrainFrozenCapacityPage(ctx context.Context, key analyticsmodel.CapacityHourKey, revision int64) (int, error)
	PruneFrozenCapacityAt(ctx context.Context, now time.Time) error
	PutCapacityFacts(ctx context.Context, facts []analyticsmodel.CapacityHour) error
	InsertComputeMetricSnapshot(ctx context.Context, row analyticsmodel.ComputeMetricSnapshot) error
	BatchInsertComputeMetricSnapshots(ctx context.Context, rows []analyticsmodel.ComputeMetricSnapshot) error
	ComputeMetricBuckets(ctx context.Context, filter analyticsmodel.ComputeMetricQuery) ([]analyticsmodel.ComputeMetricBucket, error)
	ListComputeMetricSnapshotsForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.ComputeMetricSnapshot, error)
	DeleteAllComputeMetricSnapshots(ctx context.Context) (int64, error)
	DeleteComputeMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error)

	InsertMetricSnapshot(ctx context.Context, record *model.OpenFlareMetricSnapshot) error
	ListMetricSnapshots(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareMetricSnapshot, error)
	ListLatestMetricSnapshots(ctx context.Context, nodeID string, since time.Time) ([]*model.OpenFlareMetricSnapshot, error)
	ListLatestMetricSnapshotsByNodeIDs(ctx context.Context, nodeIDs []string, since time.Time) ([]*model.OpenFlareMetricSnapshot, error)
	NodeMetricBuckets(ctx context.Context, nodeIDs []string, since, until time.Time, bucketSeconds int64) ([]analyticsmodel.NodeMetricPerformanceBucket, error)
	DeleteAllMetricSnapshots(ctx context.Context) (int64, error)
	DeleteMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error)
	BatchInsertNodeMetricSnapshots(ctx context.Context, rows []analyticsmodel.NodeMetricSnapshot) error

	// ListTrafficHourly 返回小时级流量汇总（按 node/hour 聚合，unique_visitor_count 恒 0）。
	// 三库均读取已持久化小时统计，与原始日志保留期无关。
	ListTrafficHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.NodeTrafficHourly, error)
	// ListAccessLogHourly 返回按 node/hour/host 的小时级访问日志汇总。
	ListAccessLogHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.AccessLogHourly, error)
	// ListMetricHourly 返回小时级指标聚合（avg cpu/memory + 计数器增量，reported_nodes 去重节点数）。
	ListMetricHourly(ctx context.Context, nodeID string, since time.Time) ([]analyticsmodel.NodeMetricHourly, error)

	InsertPingRecord(ctx context.Context, record *model.OpenFlarePingRecord) error
	ListPingRecords(ctx context.Context, nodeID string, taskID uint, since time.Time, limit int) ([]*model.OpenFlarePingRecord, error)
	ListRecentPingRecordsByTask(ctx context.Context, tasks map[uint]analyticsmodel.PingTaskWindow, limit int) ([]*model.OpenFlarePingRecord, error)
	DeleteAllPingRecords(ctx context.Context) (int64, error)
	DeletePingRecordsBefore(ctx context.Context, cutoff time.Time) (int64, error)
	DeletePingRecordsByTaskIDs(ctx context.Context, taskIDs []uint) (int64, error)
	BatchInsertNodePingRecords(ctx context.Context, rows []analyticsmodel.NodePingRecord) error

	InsertNetworkQualitySample(ctx context.Context, record *model.OpenFlareNetworkQualitySample) error
	BatchInsertNetworkQualitySamples(ctx context.Context, rows []analyticsmodel.NetworkQualitySample) error
	ListNetworkQualitySamplesSince(ctx context.Context, since time.Time, limit int) ([]analyticsmodel.NetworkQualitySample, error)
	ListNetworkQualitySamplesPage(ctx context.Context, since time.Time, beforeTime *time.Time, beforeID uint64, limit int) ([]analyticsmodel.NetworkQualitySample, error)
	ListNetworkQualitySamplesForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NetworkQualitySample, error)
	DeleteAllNetworkQualitySamples(ctx context.Context) (int64, error)
	DeleteNetworkQualitySamplesBefore(ctx context.Context, cutoff time.Time) (int64, error)

	InsertDNSMetricSnapshot(ctx context.Context, record *model.OpenFlareDNSMetricSnapshot) error
	BatchInsertDNSMetricSnapshots(ctx context.Context, rows []analyticsmodel.DNSMetricSnapshot) error
	ListDNSMetricSnapshots(ctx context.Context, instanceID string, since time.Time, limit int) ([]analyticsmodel.DNSMetricSnapshot, error)
	ListDNSMetricSnapshotsForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.DNSMetricSnapshot, error)
	DeleteAllDNSMetricSnapshots(ctx context.Context) (int64, error)
	DeleteDNSMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error)

	// 迁移复制用：按 id 升序分页读取。
	ListMetricSnapshotsForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NodeMetricSnapshot, error)
	ListPingRecordsForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.NodePingRecord, error)
}

// UserAccessLogStore 用户访问日志（w_user_access_logs）。
type UserAccessLogStore interface {
	ValidateForExport(ctx context.Context) error
	BatchInsert(ctx context.Context, logs []analyticsmodel.UserAccessLog) error
	// DeleteAll 清空全部用户访问日志（迁移「覆盖目标库已有日志」幂等前提用）。
	DeleteAll(ctx context.Context) (int64, error)
	DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error)
	Count(ctx context.Context, filter analyticsmodel.AccessLogFilter) (uint64, error)
	List(ctx context.Context, filter analyticsmodel.AccessLogFilter, page, pageSize int) ([]analyticsmodel.UserAccessLog, uint64, error)
	// GetDailyTrend returns consecutive UTC calendar days starting at a UTC midnight.
	GetDailyTrend(ctx context.Context, start time.Time, days int) ([]analyticsmodel.DailyTrend, error)
	GetBrowserDistribution(ctx context.Context, startTime time.Time) ([]analyticsmodel.BrowserShare, error)
	GetTopActiveUsers(ctx context.Context, startTime time.Time, limit int) ([]analyticsmodel.TopUser, error)
	// ListForMigration 按 id 升序分页读取（迁移复制用）。
	ListForMigration(ctx context.Context, afterID uint64, limit int) ([]analyticsmodel.UserAccessLog, error)
	// MigrationRange 返回源表 created_at 的最小/最大值（空表返回零值），迁移预建分区用。
	MigrationRange(ctx context.Context) (from, to time.Time, err error)
}

// StatusStore 日志库状态（供管理端状态端点）。
type StatusStore interface {
	ActiveDatabase(ctx context.Context) (string, error)
	ClickHouseOperationalStats(ctx context.Context) (*analyticsmodel.ClickHouseOperationalStats, error) // 仅 CH 激活时非 nil
}

// Store 聚合当前生效日志库的全部域存储。
type Store struct {
	AccessLogs     AccessLogStore
	Observability  ObservabilityStore
	UserAccessLogs UserAccessLogStore
	Status         StatusStore
}
