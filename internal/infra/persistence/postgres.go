// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"go.opentelemetry.io/otel/attribute"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/plugin/dbresolver"
	"gorm.io/plugin/opentelemetry/tracing"
)

// baseTracingOptionCount 是 newGORMTracingPlugin 预置的 tracing 选项数量。
const baseTracingOptionCount = 3

var (
	db *gorm.DB
)

func init() {
	if !config.Config.Database.Enabled {
		// PostgreSQL 禁用，使用 SQLite
		initSQLite()
		return
	}

	initPostgres()
}

func newGORMConfig() *gorm.Config {
	return &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
		NowFunc:                                  func() time.Time { return time.Now().UTC() },
		Logger: &gormZapLogger{
			logLevel:                  parseLogLevel(config.Config.Database.LogLevel),
			slowThreshold:             config.Config.Database.SlowThreshold,
			ignoreRecordNotFoundError: config.Config.App.IsProduction(),
		},
	}
}

const defaultSQLitePath = "./data/openflare.db"

// SQLitePath 返回当前生效的 SQLite 数据库文件路径（配置为空时回退默认路径）。
func SQLitePath() string {
	if config.Config.Database.SQLitePath != "" {
		return config.Config.Database.SQLitePath
	}
	return defaultSQLitePath
}

// initSQLite 初始化 SQLite 数据库（PostgreSQL 禁用时的后备方案）
func initSQLite() {
	if err := RegisterSQLiteAddressKey(); err != nil {
		log.Fatalf("[SQLite] register address key failed: %v", err)
	}
	sqlitePath := SQLitePath()

	var err error
	separator := "?"
	if strings.Contains(sqlitePath, "?") {
		separator = "&"
	}
	// Apply the busy timeout to every connection opened by the driver.
	db, err = gorm.Open(sqlite.Open(sqlitePath+separator+"_pragma=busy_timeout%285000%29"), newGORMConfig())
	if err != nil {
		log.Fatalf("[SQLite] init connection failed: %v\n", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		log.Fatalf("[SQLite] load sql db failed: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	if err = enableSQLiteWAL(db); err != nil {
		log.Fatalf("[SQLite] enable WAL failed: %v\n", err)
	}

	// Trace 注入
	if err = db.Use(
		newGORMTracingPlugin([]attribute.KeyValue{
			attribute.String("db.instance", sqlitePath),
			attribute.String("db.system", "SQLite"),
		}),
	); err != nil {
		log.Fatalf("[SQLite] init trace failed: %v\n", err)
	}

	log.Printf("[SQLite] initialized (path: %s)\n", sqlitePath)
}

// enableSQLiteWAL 在文件数据库上启用 WAL；内存数据库仅支持 memory 日志模式。
func enableSQLiteWAL(database *gorm.DB) error {
	var mode string
	if err := database.Raw("PRAGMA journal_mode = WAL").Scan(&mode).Error; err != nil {
		return err
	}
	if mode != "wal" && mode != "memory" {
		return fmt.Errorf("unexpected SQLite journal mode: %s", mode)
	}
	return nil
}

// initPostgres 初始化 PostgreSQL 数据库
func initPostgres() {
	ctx, cancel := context.WithTimeout(context.Background(), dependencyStartupTimeout)
	err := connectPostgres(ctx)
	cancel()
	if err != nil {
		log.Fatalf("[PostgreSQL] startup failed: %v", err)
	}
}

// Use the same startup budget for the primary and any configured replicas.
// Do not publish the package-level DB until every required pool is ready.
func connectPostgres(ctx context.Context) error {
	dbConfig := config.Config.Database

	// 构建主库 DSN 并连接
	primaryDSN := buildDSN(dbConfig.Host, dbConfig.Port, dbConfig.Username, dbConfig.Password)

	pgConfig := postgres.Config{
		DSN:                  primaryDSN,
		PreferSimpleProtocol: dbConfig.PreferSimpleProtocol,
	}

	database, err := openReadyPostgres(ctx, pgConfig)
	if err != nil {
		return fmt.Errorf("primary: %w", err)
	}

	// Trace 注入
	if err = database.Use(
		newGORMTracingPlugin([]attribute.KeyValue{
			attribute.String("db.instance", dbConfig.Database),
			attribute.String("db.ip", dbConfig.Host),
			attribute.String("server.address", net.JoinHostPort(dbConfig.Host, strconv.Itoa(dbConfig.Port))),
			attribute.String("db.system", "PostgreSQL"),
		}),
	); err != nil {
		return fmt.Errorf("initialize tracing: %w", err)
	}

	if err := configurePostgresReplicas(ctx, database, dbConfig); err != nil {
		return err
	}

	// 获取通用数据库对象设置连接池
	sqlDB, err := database.DB()
	if err != nil {
		return fmt.Errorf("obtain primary pool: %w", err)
	}

	sqlDB.SetMaxIdleConns(dbConfig.MaxIdleConn)
	sqlDB.SetMaxOpenConns(dbConfig.MaxOpenConn)
	sqlDB.SetConnMaxLifetime(time.Duration(dbConfig.ConnMaxLifetime) * time.Second)
	sqlDB.SetConnMaxIdleTime(time.Duration(dbConfig.ConnMaxIdleTime) * time.Second)
	db = database
	return nil
}

// The resolver receives existing pools: each replica shares the startup
// deadline and must pass its readiness probe before becoming selectable.
func configurePostgresReplicas(ctx context.Context, database *gorm.DB, cfg config.DatabaseConfig) error {
	if len(cfg.Replicas) == 0 {
		log.Println("[PostgreSQL] initialized in Standalone mode")
		return nil
	}
	replicas := make([]gorm.Dialector, 0, len(cfg.Replicas))
	for _, replica := range cfg.Replicas {
		username := replica.Username
		if username == "" {
			username = cfg.Username
		}
		password := replica.Password
		if password == "" {
			password = cfg.Password
		}
		replicaDB, err := openReadyPostgres(ctx, postgres.Config{
			DSN:                  buildDSN(replica.Host, replica.Port, username, password),
			PreferSimpleProtocol: cfg.PreferSimpleProtocol,
		})
		if err != nil {
			return fmt.Errorf("replica %s: %w", replica.Host, err)
		}
		pool, err := replicaDB.DB()
		if err != nil {
			return fmt.Errorf("replica pool: %w", err)
		}
		replicas = append(replicas, postgres.New(postgres.Config{Conn: pool}))
	}

	resolver := dbresolver.Register(dbresolver.Config{
		Replicas: replicas,
		Policy:   dbresolver.RandomPolicy{},
	})
	resolver.SetMaxIdleConns(cfg.MaxIdleConn).
		SetMaxOpenConns(cfg.MaxOpenConn).
		SetConnMaxLifetime(time.Duration(cfg.ConnMaxLifetime) * time.Second).
		SetConnMaxIdleTime(time.Duration(cfg.ConnMaxIdleTime) * time.Second)
	if err := database.Use(resolver); err != nil {
		return fmt.Errorf("initialize dbresolver: %w", err)
	}
	log.Printf("[PostgreSQL] initialized in Primary-Replica mode (%d replicas)\n", len(replicas))
	return nil
}

// Construct the pool once, then ping with a context instead of GORM's
// automatic context-free ping. Failed attempts reuse the same pool.
func openReadyPostgres(ctx context.Context, pgConfig postgres.Config) (*gorm.DB, error) {
	gormConfig := newGORMConfig()
	gormConfig.DisableAutomaticPing = true
	database, err := gorm.Open(postgres.New(pgConfig), gormConfig)
	if err != nil {
		return nil, err
	}
	pool, err := database.DB()
	if err != nil {
		return nil, err
	}
	if err := waitForDependency(ctx, "PostgreSQL", pool.PingContext, dependencyStartupRetryDelay); err != nil {
		_ = pool.Close() // Startup failed; the pool is never published.
		return nil, err
	}
	return database, nil
}

// newGORMTracingPlugin 构造数据库链路追踪插件。查询参数只保留占位符，避免凭据等绑定值进入 Span。
func newGORMTracingPlugin(attrs []attribute.KeyValue, extraOptions ...tracing.Option) gorm.Plugin {
	options := make([]tracing.Option, 0, baseTracingOptionCount+len(extraOptions))
	options = append(options,
		tracing.WithoutMetrics(),
		tracing.WithoutQueryVariables(),
		tracing.WithAttributes(attrs...),
	)
	options = append(options, extraOptions...)
	return tracing.NewPlugin(options...)
}

// buildDSN 构建 PostgreSQL DSN
func buildDSN(host string, port int, username, password string) string {
	cfg := config.Config.Database
	pqURL := &url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(host, strconv.Itoa(port)),
		Path:   cfg.Database,
	}
	if username != "" {
		pqURL.User = url.UserPassword(username, password)
	}

	query := pqURL.Query()
	sslMode := cfg.SSLMode
	if sslMode == "" {
		sslMode = "disable"
	}
	query.Set("sslmode", sslMode)
	if cfg.ApplicationName != "" {
		query.Set("application_name", cfg.ApplicationName)
	}
	if cfg.SearchPath != "" {
		query.Set("search_path", cfg.SearchPath)
	}
	if cfg.DefaultQueryExecMode != "" {
		query.Set("default_query_exec_mode", cfg.DefaultQueryExecMode)
	}
	if cfg.StatementCacheCapacity > 0 {
		query.Set("statement_cache_capacity", strconv.Itoa(cfg.StatementCacheCapacity))
	}

	rawQuery := query.Encode()
	if cfg.TimeZone != "" {
		if rawQuery != "" {
			rawQuery += "&"
		}
		rawQuery += "TimeZone=" + cfg.TimeZone
	}
	pqURL.RawQuery = rawQuery

	return pqURL.String()
}

type primaryReadsContextKey struct{}

// WithPrimaryReads keeps configuration assembly reads on the same database as writes.
func WithPrimaryReads(ctx context.Context) context.Context {
	return context.WithValue(ctx, primaryReadsContextKey{}, true)
}

// DB 返回带上下文追踪的 GORM 数据库实例
func DB(ctx context.Context) *gorm.DB {
	if tx := txFromContext(ctx); tx != nil {
		return tx.WithContext(ctx)
	}
	if db == nil {
		return nil
	}
	conn := db.WithContext(ctx)
	if ctx != nil && ctx.Value(primaryReadsContextKey{}) == true {
		return conn.Clauses(dbresolver.Write)
	}
	return conn
}

// SetDB sets the package-level database instance for testing.
func SetDB(d *gorm.DB) {
	db = d
}
