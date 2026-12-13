// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package testhelper 提供测试辅助工具
package testhelper

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/logschema"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"

	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	configTypeSystem     = "system"
	configTypeBusiness   = "business"
	configValueTrue      = "true"
	configValueFalse     = "false"
	defaultOpenFlareRepo = "Rain-kl/OpenFlare"
)

// SetupTestEnvironment initializes an in-memory SQLite DB, seeds default configurations,
// starts miniredis, and overrides the global db/Redis clients. It returns a cleanup function.
func SetupTestEnvironment(t *testing.T) (*gorm.DB, *miniredis.Miniredis, func()) {
	t.Helper()
	// Initialize GORM in-memory SQLite
	require.NoError(t, db.RegisterSQLiteAddressKey())
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("failed to open in-memory SQLite db: %v", err)
	}

	// Limit to 1 open connection for SQLite :memory: to keep the database in one shared connection
	if sqlDB, err := sqliteDB.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}

	// AutoMigrate all tables
	err = sqliteDB.AutoMigrate(
		&fixtures.User{},
		&fixtures.AuthSource{},
		&fixtures.ExternalAccount{},
		&model.SystemConfig{},
		&fixtures.OpenFlarePoWPolicy{},
		&model.Upload{},
		&model.UploadStat{},
		&model.TaskExecution{},
		&model.Template{},
		&fixtures.AccessToken{},
		&model.Schedule{},
		&model.AppVersion{},
	)
	if err != nil {
		t.Fatalf("failed to auto migrate tables: %v", err)
	}

	// Set global db
	db.SetDB(sqliteDB)

	// Start miniredis
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to start miniredis: %v", err)
	}

	// Hook up Redis Client to miniredis
	redisClient := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
		MaintNotificationsConfig: &maintnotifications.Config{
			Mode: maintnotifications.ModeDisabled,
		},
	})
	db.Redis = redisClient

	// Seed default configurations
	seedDefaultConfigs(t, sqliteDB)

	// Cleanup function
	cleanup := func() {
		runExtraCleanups()
		settings.StopSystemConfigCacheListener()
		identity.StopAuthSourceCacheListener()
		objectstore.StopPubSubListener()
		settings.ResetSystemConfigRAMCacheForTest()
		_ = redisClient.Close()
		mr.Close()
		// Reset database and Redis references
		db.SetDB(nil)
		db.Redis = nil
	}

	return sqliteDB, mr, cleanup
}

func getSeedConfigsPart1() []model.SystemConfig {
	return []model.SystemConfig{
		{
			Key:         model.ConfigKeyUploadAllowedExtensions,
			Value:       "jpg,png,webp",
			Type:        configTypeSystem,
			Description: "允许上传的图片扩展名（逗号分隔）",
		},
		{
			Key:         model.ConfigKeySiteName,
			Value:       "OpenFlare",
			Type:        configTypeSystem,
			Description: "系统平台的展示名称",
		},
		{
			Key:         model.ConfigKeyPasswordLoginEnabled,
			Value:       configValueTrue,
			Type:        configTypeSystem,
			Description: "是否允许使用账号密码登录",
		},
		{
			Key:         model.ConfigKeyRegistrationEnabled,
			Value:       configValueFalse,
			Type:        configTypeSystem,
			Description: "控制普通用户是否可以自主注册（true/false）",
		},
		{
			Key:         model.ConfigKeyPasswordRegisterEnabled,
			Value:       configValueFalse,
			Type:        configTypeSystem,
			Description: "是否允许通过密码创建本地账号",
		},
		{
			Key:         model.ConfigKeyOIDCLoginEnabled,
			Value:       configValueTrue,
			Type:        configTypeSystem,
			Description: "是否允许使用第三方 OIDC 认证源登录",
		},
		{
			Key:         model.ConfigKeyMaxAPIKeysPerUser,
			Value:       "5",
			Type:        configTypeBusiness,
			Description: "限制每个普通用户可以创建的 API Key 最大数量",
		},
		{
			Key:         model.ConfigKeyCapLoginEnabled,
			Value:       configValueFalse,
			Type:        configTypeSystem,
			Description: "是否启用登录人机验证（true/false）",
		},
		{
			Key:         model.ConfigKeyCapAutoSolve,
			Value:       configValueTrue,
			Type:        configTypeSystem,
			Description: "打开页面后是否自动开始计算，关闭则需用户手动点击触发",
		},
		{
			Key:         model.ConfigKeyCapChallengeCount,
			Value:       "1",
			Type:        configTypeSystem,
			Description: "客户端需求解的 PoW 难题总数，默认 1，推荐 1～5",
		},
		{
			Key:         model.ConfigKeyCapChallengeSize,
			Value:       "32",
			Type:        configTypeSystem,
			Description: "人机验证盐值长度",
		},
		{
			Key:         model.ConfigKeyCapChallengeDifficulty,
			Value:       "4",
			Type:        configTypeSystem,
			Description: "人机验证 PoW 难度（目标前缀长度）",
		},
		{
			Key:         model.ConfigKeyCapChallengeTTL,
			Value:       "600",
			Type:        configTypeSystem,
			Description: "人机验证难题有效时间（秒）",
		},
		{
			Key:         model.ConfigKeyCapTokenTTL,
			Value:       "1200",
			Type:        configTypeSystem,
			Description: "人机验证兑换凭证有效时间（秒）",
		},
	}
}

func getSeedConfigsPart2() []model.SystemConfig {
	return []model.SystemConfig{
		{
			Key:         model.ConfigKeyServerAddress,
			Value:       "",
			Type:        configTypeSystem,
			Description: "服务器地址（用于跨域源控制，不设定则允许任意源）",
		},
		{
			Key:         model.ConfigKeySMTPHost,
			Value:       "",
			Type:        configTypeSystem,
			Description: "SMTP 服务器地址（例如 smtp.example.com）",
		},
		{
			Key:         model.ConfigKeySMTPPort,
			Value:       "587",
			Type:        configTypeSystem,
			Description: "SMTP 端口（例如 587 或 465）",
		},
		{
			Key:         model.ConfigKeySMTPUsername,
			Value:       "",
			Type:        configTypeSystem,
			Description: "SMTP 账户（如 sender@example.com）",
		},
		{
			Key:         model.ConfigKeySMTPPassword,
			Value:       "",
			Type:        configTypeSystem,
			Description: "SMTP 访问凭证（授权码/密码）",
		},
		{
			Key:         model.ConfigKeyEmailLoginVerificationEnabled,
			Value:       configValueFalse,
			Type:        configTypeSystem,
			Description: "是否开启邮箱登录验证（true/false）",
		},
		{
			Key:         model.ConfigKeyEmailRegisterVerificationEnabled,
			Value:       configValueFalse,
			Type:        configTypeSystem,
			Description: "是否开启邮箱注册验证（true/false）",
		},
		{
			Key:         model.ConfigKeyMenuDisplayConfig,
			Value:       "{}",
			Type:        configTypeSystem,
			Description: "目录显示配置（JSON 字符串，格式为 {url: enabled}）",
		},
		{
			Key:         model.ConfigKeySearchEngineIndexingEnabled,
			Value:       configValueFalse,
			Type:        configTypeSystem,
			Description: "是否允许搜索引擎检索",
		},
		{
			Key:         model.ConfigKeyFileAccessWhitelist,
			Value:       `["avatar"]`,
			Type:        configTypeSystem,
			Description: "免登录访问的文件业务类型白名单",
		},
		{
			Key:         model.ConfigKeyDiskCacheMaxSizeMB,
			Value:       "100",
			Type:        configTypeSystem,
			Description: "磁盘缓存最大空间大小 (MB)",
		},
		{
			Key:         model.ConfigKeyDiskCacheTTLMinutes,
			Value:       "60",
			Type:        configTypeSystem,
			Description: "磁盘缓存默认有效期 (分钟)",
		},
		{
			Key:         model.ConfigKeyDiskCacheLRUEnabled,
			Value:       configValueTrue,
			Type:        configTypeSystem,
			Description: "是否启用 LRU 淘汰机制",
		},
		{
			Key:         model.ConfigKeyLoginSessionTTLHours,
			Value:       "0",
			Type:        configTypeSystem,
			Description: "登录会话过期时间 (小时，0表示浏览器关闭后自动退出，-1表示永不过期)",
		},
		{
			Key:         model.ConfigKeyUpdateUpstreamRepository,
			Value:       defaultOpenFlareRepo,
			Type:        configTypeSystem,
			Description: "GitHub Actions Release 上游仓库（owner/repo 或 GitHub 仓库地址）",
		},
		{
			Key:         model.ConfigKeyStorageConfig,
			Value:       `{"driver":"local","local":{"root":"."},"s3":{"region":"us-east-1"},"r2":{"region":"auto"},"minio":{"region":"us-east-1","path_style":true},"oss":{},"webdav":{}}`,
			Type:        configTypeSystem,
			Description: "文件存储驱动及连接配置（JSON）",
		},
		{
			Key:         model.ConfigKeyTunnelUpdateRepo,
			Value:       defaultOpenFlareRepo,
			Type:        configTypeSystem,
			Description: "隧道组件（openflare-relay / openflared）GitHub Release 更新仓库",
		},
		{
			Key:         model.ConfigKeyTunnelHeartbeatInterval,
			Value:       "5000",
			Type:        configTypeSystem,
			Description: "隧道中继与连接器心跳周期（毫秒）",
		},
		{
			Key:         model.ConfigKeyTunnelLeaseTTLSeconds,
			Value:       "30",
			Type:        configTypeSystem,
			Description: "中继连接租约有效时间（秒）",
		},
		{
			Key:         model.ConfigKeyTunnelDefaultHARelays,
			Value:       "2",
			Type:        configTypeBusiness,
			Description: "每条隧道连接器默认并行挂载的冗余中继节点数",
		},
		{
			Key:         model.ConfigKeyPagesMaxPackageSizeMB,
			Value:       "100",
			Type:        configTypeBusiness,
			Description: "Pages 部署包上传大小上限（MiB）",
		},
		{
			Key:         model.ConfigKeyPagesMaxHistoryCount,
			Value:       "20",
			Type:        configTypeBusiness,
			Description: "Pages 每个项目最大历史部署保留数（0 表示不限制）",
		},
		{
			Key:         model.ConfigKeyLogRetentionDaysPostgres,
			Value:       "90",
			Type:        configTypeBusiness,
			Description: "PostgreSQL 日志保留天数（访问日志与可观测统一）",
		},
		{
			Key:         model.ConfigKeyLogRetentionDaysSQLite,
			Value:       "90",
			Type:        configTypeBusiness,
			Description: "SQLite 日志保留天数",
		},
		{
			Key:         model.ConfigKeyLogRetentionDaysClickHouse,
			Value:       "90",
			Type:        configTypeBusiness,
			Description: "ClickHouse 日志保留天数",
		},
		{Key: model.ConfigKeyIntelligenceEngineEnabled, Value: "true", Type: configTypeBusiness, Description: "启用情报中心检测引擎和 IP 评分"},
		{Key: model.ConfigKeyRequestDetailCaptureEnabled, Value: configValueFalse, Type: configTypeBusiness, Description: "保存安全命中请求的受限详情（默认关闭）"},
		{Key: model.ConfigKeyRequestDetailRetentionDays, Value: "3", Type: configTypeBusiness, Description: "新请求详情保留天数（1 至 30 天）"},
		{
			Key:         model.ConfigKeyNetworkQualityEnabled,
			Value:       configValueFalse,
			Type:        configTypeBusiness,
			Description: "是否启用网络质量矩阵、情报数据集与 SmartDNS 延迟质量分析",
		},
		{
			Key:         model.ConfigKeyNetIntelDataDir,
			Value:       "data/netintel",
			Type:        configTypeSystem,
			Description: "网络情报数据库本地存储目录",
		},
		{
			Key:         model.ConfigKeyNetIntelGeoIPSource,
			Value:       "fyralabs",
			Type:        configTypeSystem,
			Description: "GeoIP/ASN 数据库下载源",
		},
		{
			Key:         model.ConfigKeyNetIntelCAIDAEnabled,
			Value:       configValueFalse,
			Type:        configTypeSystem,
			Description: "是否开启运行期 CAIDA AS Relationships 同步",
		},
		{
			Key:         model.ConfigKeyNetIntelAutoProbeEnabled,
			Value:       configValueTrue,
			Type:        configTypeSystem,
			Description: "是否启用边缘节点后台自动路由探测",
		},
	}
}

func getSeedConfigsPart3() []model.SystemConfig {
	return []model.SystemConfig{
		{
			Key:         model.ConfigKeySmartDNSEnabled,
			Value:       configValueTrue,
			Type:        configTypeSystem,
			Description: "是否启用 SmartDNS 权威智能解析服务",
		},
		{
			Key:         model.ConfigKeySmartDNSDelegationDomain,
			Value:       "",
			Type:        configTypeSystem,
			Description: "SmartDNS 全局委派主域名（如 edge.example.com）",
		},
		{
			Key:         model.ConfigKeySmartDNSNSHosts,
			Value:       "[]",
			Type:        configTypeSystem,
			Description: "SmartDNS 权威 NS 主机名列表（JSON 数组）",
		},
		{
			Key:         model.ConfigKeySmartDNSDefaultTTL,
			Value:       "60",
			Type:        configTypeSystem,
			Description: "SmartDNS 默认解析应答 TTL（秒）",
		},
		{
			Key:         model.ConfigKeySmartDNSDiscoveryToken,
			Value:       "",
			Type:        configTypeSystem,
			Description: "独立 SmartDNS 实例自动发现注册令牌",
		},
		{
			Key:         model.ConfigKeySmartDNSSnapshotIntervalSeconds,
			Value:       "10",
			Type:        configTypeSystem,
			Description: "SmartDNS 不可变运行时快照刷新间隔（秒）",
		},
		{
			Key:         model.ConfigKeySmartDNSUpdateRepo,
			Value:       defaultOpenFlareRepo,
			Type:        configTypeSystem,
			Description: "独立 SmartDNS 实例发布版本查询仓库",
		},
	}
}

func seedDefaultConfigs(t *testing.T, tx *gorm.DB) {
	t.Helper()
	defaultConfigs := append(getSeedConfigsPart1(), getSeedConfigsPart2()...)
	defaultConfigs = append(defaultConfigs, getSeedConfigsPart3()...)
	defaultConfigs = append(defaultConfigs, model.SystemConfig{Key: model.ConfigKeyPoWPage, Value: `{"template":"shield","widget":"progress"}`, Type: configTypeBusiness})
	defaultConfigs = append(defaultConfigs, model.SystemConfig{Key: model.ConfigKeySiteAuthHTML, Type: configTypeBusiness})

	if err := tx.Create(&defaultConfigs).Error; err != nil {
		t.Fatalf("failed to seed default system configs: %v", err)
	}

	publicKeys := map[string]struct{}{
		model.ConfigKeyUploadAllowedExtensions:          {},
		model.ConfigKeySiteName:                         {},
		model.ConfigKeyPasswordLoginEnabled:             {},
		model.ConfigKeyRegistrationEnabled:              {},
		model.ConfigKeyPasswordRegisterEnabled:          {},
		model.ConfigKeyOIDCLoginEnabled:                 {},
		model.ConfigKeyMaxAPIKeysPerUser:                {},
		model.ConfigKeyCapLoginEnabled:                  {},
		model.ConfigKeyCapAutoSolve:                     {},
		model.ConfigKeyEmailLoginVerificationEnabled:    {},
		model.ConfigKeyEmailRegisterVerificationEnabled: {},
		model.ConfigKeyMenuDisplayConfig:                {},
		model.ConfigKeySearchEngineIndexingEnabled:      {},
		model.ConfigKeyFileAccessWhitelist:              {},
		model.ConfigKeyNetworkQualityEnabled:            {},
	}
	keys := make([]string, 0, len(publicKeys))
	for key := range publicKeys {
		keys = append(keys, key)
	}
	if err := tx.Model(&model.SystemConfig{}).
		Where("key IN ?", keys).
		Update("visibility", model.ConfigVisibilityVisible).Error; err != nil {
		t.Fatalf("failed to seed public system config visibility: %v", err)
	}

	// Also seed these in miniredis context if required, but they are stored in postgres first.
	// We'll write configs to miniredis in actual handlers.
	for _, config := range defaultConfigs {
		if _, ok := publicKeys[config.Key]; ok {
			config.Visibility = model.ConfigVisibilityVisible
		}
		_ = db.HSetJSON(context.Background(), settings.SystemConfigRedisHashKey, config.Key, &config)
	}
}

// SetupNetworkQualityDB installs the shared SQLite fixture for serial network quality and tools tests.
func SetupNetworkQualityDB(t *testing.T) {
	t.Helper()
	// Matrix pruning compares SQLite timestamp text to a UTC cutoff. Match the production GORM clock.
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
		NowFunc:                                  func() time.Time { return time.Now().UTC() },
	})
	require.NoError(t, err)
	conn, err := database.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() {
		db.SetDB(nil)
		require.NoError(t, conn.Close())
	})
	require.NoError(t, database.AutoMigrate(
		&model.SystemConfig{},
		&fixtures.OpenFlareNode{},
		&fixtures.OpenFlareNetworkQualityMatrix{},
		&fixtures.OpenFlareASTopologyEdge{},
		&fixtures.OpenFlareTracerouteRecord{},
		&fixtures.OpenFlareProbeTarget{},
		&fixtures.OpenFlareProbeTargetState{},
	))
	db.SetDB(database)
	SetupLogStoresForTest(t)
	ctx := context.Background()
	require.NoError(t, settings.SaveOrUpdateBusinessSystemConfig(ctx, model.ConfigKeyNetworkQualityEnabled, configValueTrue))
	t.Cleanup(func() {
		require.NoError(t, settings.InvalidateSystemConfigCache(ctx, model.ConfigKeyNetworkQualityEnabled))
	})
}

// SetupLogStoresForTest 将 logstore 指向测试已通过 db.SetDB 注入的 sqlite 库，
// 并注册立即 flush 的 hooks，使 repository 层日志写入对后续读取立即可见。
// 调用方必须先 db.SetDB(sqliteDB)（并迁移业务表），本函数负责迁移日志分析表。
func SetupLogStoresForTest(t *testing.T) {
	t.Helper()

	gdb := db.DB(context.Background())
	// SQLite AutoMigrate can rebuild an existing table underneath its
	// projection view. Keep production Goose tables and only create missing fixtures.
	for _, table := range []any{
		&analyticsmodel.NodeAccessLog{}, &analyticsmodel.UserAccessLog{}, &analyticsmodel.NodeMetricSnapshot{},
		&analyticsmodel.NetworkQualitySample{}, &analyticsmodel.DNSMetricSnapshot{},
	} {
		if !gdb.Migrator().HasTable(table) {
			require.NoError(t, gdb.Migrator().CreateTable(table))
		}
	}
	logschema.InstallHourSchema(t, gdb)
	SetupMigratedLogStoreHooks(t)
}

// SeedAccessLogs writes test fixtures synchronously without a background writer.
func SeedAccessLogs(ctx context.Context, records []*model.OpenFlareAccessLog) error {
	store, err := logstore.Active(ctx)
	if err != nil {
		return err
	}
	return store.AccessLogs.BatchInsertNodeAccessLogs(ctx, logstore.AccessRows(records))
}

// SetupMigratedLogStoreHooks installs synchronous metric hooks on a real Goose schema.
func SetupMigratedLogStoreHooks(t *testing.T) {
	t.Helper()
	logstore.ResetForTest()
	logstore.SetConfigReader(func(_ context.Context, key string) (string, error) {
		if key == model.ConfigKeyLogDatabase {
			return "sqlite", nil
		}
		return "", nil
	})
	store, err := logstore.Active(context.Background())
	require.NoError(t, err)

	logstore.SetObservabilityHooks(logstore.ObservabilityHooks{
		QueueMetricSnapshot: func(record analyticsmodel.NodeMetricSnapshot) {
			if err := store.Observability.BatchInsertNodeMetricSnapshots(context.Background(), []analyticsmodel.NodeMetricSnapshot{record}); err != nil {
				t.Errorf("batch insert node metric snapshots failed in test hook: %v", err)
			}
		},
		QueueNetworkQualitySample: func(record analyticsmodel.NetworkQualitySample) {
			if err := store.Observability.BatchInsertNetworkQualitySamples(context.Background(), []analyticsmodel.NetworkQualitySample{record}); err != nil {
				t.Errorf("batch insert network quality samples failed in test hook: %v", err)
			}
		},
		QueueDNSMetricSnapshot: func(record analyticsmodel.DNSMetricSnapshot) {
			if err := store.Observability.BatchInsertDNSMetricSnapshots(context.Background(), []analyticsmodel.DNSMetricSnapshot{record}); err != nil {
				t.Errorf("batch insert DNS metric snapshots failed in test hook: %v", err)
			}
		},
	})

	t.Cleanup(func() {
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
		logstore.SetObservabilityHooks(logstore.ObservabilityHooks{})
		logstore.ResetForTest()
	})
}
