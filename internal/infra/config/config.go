// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package config 负责应用配置的加载、解析与环境变量覆盖。
package config

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// 默认队列优先级
const (
	webhookQueuePriority   = 10
	whitelistQueuePriority = 5
	defaultQueuePriority   = 3
)

const defaultPostgresMaxIdleConns = 16

// Config 全局配置单例，初始化后在生产运行期不可变。
var Config *Model

// LoadOptions configures how configuration is loaded from YAML and environment variables.
type LoadOptions struct {
	ConfigPath string
	LookupEnv  func(string) (string, bool)
	TestMode   bool
}

// findConfigPath searches upward for the config file to handle tests running in subdirectories.
func findConfigPath(configPath string) string {
	if _, err := os.Stat(configPath); err == nil {
		return configPath
	}
	var dir strings.Builder
	dir.WriteString(".")
	for range 5 {
		dir.WriteString("/..")
		path := dir.String() + "/" + configPath
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return configPath
}

// isTest checks if the current execution context is within 'go test'.
func isTest() bool {
	if flag.Lookup("test.v") != nil {
		return true
	}
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "-test.") || strings.HasSuffix(arg, ".test") {
			return true
		}
	}
	return false
}

func init() {
	testMode := isTest()
	cfg, err := Load(LoadOptions{
		ConfigPath: os.Getenv("CONFIG_PATH"),
		LookupEnv:  os.LookupEnv,
		TestMode:   testMode,
	})
	if err != nil {
		log.Fatalf("[Config] %v\n", err)
	}
	Config = cfg
	if !testMode {
		printConfig(cfg)
	}
}

// Load parses configuration from the target file, applies environment overrides and defaults,
// and isolates external services when TestMode is enabled.
func Load(opts LoadOptions) (*Model, error) {
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	configPath := opts.ConfigPath
	if configPath == "" {
		configPath = findConfigPath("config.yaml")
	}

	v := viper.New()
	v.SetConfigFile(configPath)
	v.SetDefault("enable_webshell", false)
	v.SetDefault("demo_mode", false)
	v.SetDefault("app.session_http_only", true)
	v.SetDefault("database.max_idle_conn", defaultPostgresMaxIdleConns)
	v.AutomaticEnv()

	if err := readViperConfig(v, configPath, opts.TestMode); err != nil {
		return nil, err
	}

	var cfg Model
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("parse config failed: %w", err)
	}

	applyEnvOverrides(&cfg, lookupEnv)
	applyDefaults(&cfg)
	if !opts.TestMode && cfg.App.IsProduction() && isWeakSessionSecret(cfg.App.SessionSecret) {
		return nil, errors.New("app.session_secret (APP_SESSION_SECRET) must be set to a unique random value in production")
	}
	if opts.TestMode {
		applyTestModeOverrides(&cfg, lookupEnv)
	}
	return &cfg, nil
}

func readViperConfig(v *viper.Viper, configPath string, testMode bool) error {
	err := v.ReadInConfig()
	if err == nil {
		return nil
	}
	var notFoundErr viper.ConfigFileNotFoundError
	if !errors.As(err, &notFoundErr) {
		if _, statErr := os.Stat(configPath); statErr == nil { //nolint:gosec // configPath comes from caller or CONFIG_PATH
			return fmt.Errorf("read config failed: %w", err)
		}
	}
	if !testMode {
		log.Println("[Config] no config file found, using environment variables only")
	}
	v.SetConfigType("yaml")
	if initErr := v.ReadConfig(strings.NewReader("")); initErr != nil {
		return fmt.Errorf("failed to init empty config: %w", initErr)
	}
	return nil
}

func applyTestModeOverrides(c *Model, lookupEnv func(string) (string, bool)) {
	if c.App.SessionSecret == "" {
		c.App.SessionSecret = "openflare-test-session-key-fixture"
	}

	// Disable DB/Redis/SmartDNS in tests to avoid accidental connections to local services.
	c.Database.Enabled = false
	c.Database.SQLitePath = ":memory:"
	c.Redis.Enabled = false
	c.SmartDNS.Enabled = false

	// Opt in with CLICKHOUSE_ENABLED=true for live integration tests (e.g. -tags live_ch).
	if v, ok := lookupEnv("CLICKHOUSE_ENABLED"); !ok {
		c.ClickHouse.Enabled = false
	} else if b, err := strconv.ParseBool(v); err != nil || !b {
		c.ClickHouse.Enabled = false
	}
}

func applyDefaults(c *Model) {
	if strings.TrimSpace(c.App.Addr) == "" {
		c.App.Addr = ":3000"
	}
	if c.App.APIPrefix == "" {
		c.App.APIPrefix = "/api"
	}
	if c.App.SessionCookieName == "" {
		c.App.SessionCookieName = "openflare_session_id"
	}
	if c.App.GracefulShutdownTimeout <= 0 {
		c.App.GracefulShutdownTimeout = 30
	}
	if c.App.SessionAge <= 0 {
		c.App.SessionAge = 86400
	}
	if c.Otel.TracerName == "" {
		c.Otel.TracerName = "github.com/Rain-kl/OpenFlare"
	}
	if strings.TrimSpace(c.SmartDNS.ListenAddr) == "" {
		c.SmartDNS.ListenAddr = ":53"
	}
	if strings.TrimSpace(c.SmartDNS.EmbeddedName) == "" {
		c.SmartDNS.EmbeddedName = "Embedded SmartDNS"
	}
	if strings.TrimSpace(c.SmartDNS.DataDir) == "" {
		c.SmartDNS.DataDir = "data/smartdns"
	}
	if len(c.Worker.Queues) == 0 {
		c.Worker.Queues = []QueueConfig{
			{Name: "webhook", Priority: webhookQueuePriority},
			{Name: "whitelist_only", Priority: whitelistQueuePriority},
			{Name: "default", Priority: defaultQueuePriority},
		}
	}
	if c.DemoMode {
		// Demo mode must never allow remote shell execution regardless of ENABLE_WEBSHELL.
		c.EnableWebShell = false
	}
	applyClickHouseDefaults(c)
}

func applyClickHouseDefaults(c *Model) {
	// 未显式启用（缺省或 enabled: false）时保持关闭，不再强制打开；
	// 显式启用后补齐连接默认参数。
	if c.ClickHouse.Database == "" {
		c.ClickHouse.Database = "openflare"
	}
	if len(c.ClickHouse.Hosts) == 0 {
		c.ClickHouse.Hosts = []string{"127.0.0.1:9000"}
	}
	if c.ClickHouse.Username == "" {
		c.ClickHouse.Username = "default"
	}
	// Pool / buffer defaults target small control-plane hosts (e.g. 3c6g):
	// oversized open/idle pools waste RAM and amplify concurrent CH pressure;
	// large block buffers add client memory without helping our small batch inserts.
	if c.ClickHouse.MaxIdleConn <= 0 {
		c.ClickHouse.MaxIdleConn = 8
	}
	if c.ClickHouse.MaxOpenConn <= 0 {
		c.ClickHouse.MaxOpenConn = 16
	}
	if c.ClickHouse.ConnMaxLifetime <= 0 {
		c.ClickHouse.ConnMaxLifetime = 3600
	}
	if c.ClickHouse.DialTimeout <= 0 {
		c.ClickHouse.DialTimeout = 5
	}
	if c.ClickHouse.BlockBufferSize == 0 {
		c.ClickHouse.BlockBufferSize = 32
	}
}

type envReader struct {
	lookup func(string) (string, bool)
}

func isWeakSessionSecret(secret string) bool {
	normalized := strings.ToLower(strings.TrimSpace(secret))
	switch normalized {
	case "",
		"<uniq-random-string>",
		"change-me-to-a-random-string-in-production",
		"replace-with-random-secret",
		"changeme",
		"secret":
		return true
	default:
		return false
	}
}

func (r envReader) str(key, fallback string) string {
	if v, ok := r.lookup(key); ok {
		return v
	}
	return fallback
}

func (r envReader) intVal(key string, fallback int) int {
	if v, ok := r.lookup(key); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		} else if strings.TrimSpace(v) != "" {
			log.Printf("[Config] invalid %s value %q, using fallback\n", key, v)
		}
	}
	return fallback
}

func (r envReader) int64Val(key string, fallback int64) int64 {
	if v, ok := r.lookup(key); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		} else if strings.TrimSpace(v) != "" {
			log.Printf("[Config] invalid %s value %q, using fallback\n", key, v)
		}
	}
	return fallback
}

func (r envReader) float64Val(key string, fallback float64) float64 {
	if v, ok := r.lookup(key); ok {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		} else if strings.TrimSpace(v) != "" {
			log.Printf("[Config] invalid %s value %q, using fallback\n", key, v)
		}
	}
	return fallback
}

func (r envReader) boolVal(key string, fallback bool) bool {
	if v, ok := r.lookup(key); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		} else if strings.TrimSpace(v) != "" {
			log.Printf("[Config] invalid %s value %q, using fallback\n", key, v)
		}
	}
	return fallback
}

func envList[T any](env envReader, key string, fallback []T) []T {
	if value, ok := env.lookup(key); ok {
		var items []T
		if err := json.Unmarshal([]byte(value), &items); err == nil && items != nil {
			return items
		} else if strings.TrimSpace(value) != "" {
			log.Printf("[Config] invalid %s JSON list value, using fallback\n", key)
		}
	}
	return fallback
}

func splitAddresses(value string) []string {
	addresses := strings.Split(value, ",")
	for index := range addresses {
		addresses[index] = strings.TrimSpace(addresses[index])
	}
	return addresses
}

// applyEnvOverrides 将环境变量值覆盖到配置结构体上（仅当环境变量已设置时生效）。
func applyEnvOverrides(c *Model, lookup func(string) (string, bool)) {
	env := envReader{lookup: lookup}

	// ─── App ───
	c.EnableWebShell = env.boolVal("ENABLE_WEBSHELL", c.EnableWebShell)
	c.DemoMode = env.boolVal("DEMO_MODE", c.DemoMode)
	c.App.AppName = env.str("APP_NAME", c.App.AppName)
	c.App.Env = env.str("APP_ENV", c.App.Env)
	c.App.Addr = env.str("APP_ADDR", c.App.Addr)
	c.App.NodeID = env.int64Val("APP_NODE_ID", c.App.NodeID)
	c.App.APIPrefix = env.str("APP_API_PREFIX", c.App.APIPrefix)
	c.App.GracefulShutdownTimeout = env.intVal("APP_GRACEFUL_SHUTDOWN_TIMEOUT", c.App.GracefulShutdownTimeout)
	c.App.SessionCookieName = env.str("APP_SESSION_COOKIE_NAME", c.App.SessionCookieName)
	c.App.SessionSecret = env.str("APP_SESSION_SECRET", c.App.SessionSecret)
	c.App.SessionDomain = env.str("APP_SESSION_DOMAIN", c.App.SessionDomain)
	c.App.SessionAge = env.intVal("APP_SESSION_AGE", c.App.SessionAge)
	c.App.SessionHTTPOnly = env.boolVal("APP_SESSION_HTTP_ONLY", c.App.SessionHTTPOnly)
	c.App.SessionSecure = env.boolVal("APP_SESSION_SECURE", c.App.SessionSecure)

	// ─── Database ───
	c.Database.Host = env.str("DB_HOST", c.Database.Host)
	c.Database.Port = env.intVal("DB_PORT", c.Database.Port)
	c.Database.Username = env.str("DB_USERNAME", c.Database.Username)
	c.Database.Password = env.str("DB_PASSWORD", c.Database.Password)
	c.Database.Database = env.str("DB_NAME", c.Database.Database)
	c.Database.SSLMode = env.str("DB_SSL_MODE", c.Database.SSLMode)
	c.Database.TimeZone = env.str("DB_TIMEZONE", c.Database.TimeZone)
	c.Database.LogLevel = env.str("DB_LOG_LEVEL", c.Database.LogLevel)
	c.Database.MaxIdleConn = env.intVal("DB_MAX_IDLE_CONN", c.Database.MaxIdleConn)
	c.Database.MaxOpenConn = env.intVal("DB_MAX_OPEN_CONN", c.Database.MaxOpenConn)
	c.Database.ConnMaxLifetime = env.intVal("DB_CONN_MAX_LIFETIME", c.Database.ConnMaxLifetime)
	c.Database.ConnMaxIdleTime = env.intVal("DB_CONN_MAX_IDLE_TIME", c.Database.ConnMaxIdleTime)
	c.Database.ApplicationName = env.str("DB_APPLICATION_NAME", c.Database.ApplicationName)
	c.Database.SearchPath = env.str("DB_SEARCH_PATH", c.Database.SearchPath)
	c.Database.PreferSimpleProtocol = env.boolVal("DB_PREFER_SIMPLE_PROTOCOL", c.Database.PreferSimpleProtocol)
	c.Database.StatementCacheCapacity = env.intVal("DB_STATEMENT_CACHE_CAPACITY", c.Database.StatementCacheCapacity)
	c.Database.DefaultQueryExecMode = env.str("DB_DEFAULT_QUERY_EXEC_MODE", c.Database.DefaultQueryExecMode)
	c.Database.Replicas = envList(env, "DB_REPLICAS", c.Database.Replicas)
	if threshold, err := time.ParseDuration(env.str("DB_SLOW_THRESHOLD", "")); err == nil {
		c.Database.SlowThreshold = threshold
	}
	if _, ok := lookup("DB_HOST"); ok {
		c.Database.Enabled = true
	}
	c.Database.Enabled = env.boolVal("DB_ENABLED", c.Database.Enabled)
	c.Database.SQLitePath = env.str("SQLITE_PATH", c.Database.SQLitePath)

	// ─── Redis ───
	if v, ok := lookup("REDIS_ADDR"); ok {
		c.Redis.Addrs = splitAddresses(v)
		c.Redis.Enabled = true
	}
	c.Redis.Enabled = env.boolVal("REDIS_ENABLED", c.Redis.Enabled)
	c.Redis.Username = env.str("REDIS_USERNAME", c.Redis.Username)
	c.Redis.Password = env.str("REDIS_PASSWORD", c.Redis.Password)
	c.Redis.DB = env.intVal("REDIS_DB", c.Redis.DB)
	c.Redis.ClusterMode = env.boolVal("REDIS_CLUSTER_MODE", c.Redis.ClusterMode)
	c.Redis.MasterName = env.str("REDIS_MASTER_NAME", c.Redis.MasterName)
	c.Redis.KeyPrefix = env.str("REDIS_KEY_PREFIX", c.Redis.KeyPrefix)
	c.Redis.PoolSize = env.intVal("REDIS_POOL_SIZE", c.Redis.PoolSize)
	c.Redis.MinIdleConn = env.intVal("REDIS_MIN_IDLE_CONN", c.Redis.MinIdleConn)
	c.Redis.DialTimeout = env.intVal("REDIS_DIAL_TIMEOUT", c.Redis.DialTimeout)
	c.Redis.ReadTimeout = env.intVal("REDIS_READ_TIMEOUT", c.Redis.ReadTimeout)
	c.Redis.WriteTimeout = env.intVal("REDIS_WRITE_TIMEOUT", c.Redis.WriteTimeout)
	c.Redis.MaxRetries = env.intVal("REDIS_MAX_RETRIES", c.Redis.MaxRetries)
	c.Redis.PoolTimeout = env.intVal("REDIS_POOL_TIMEOUT", c.Redis.PoolTimeout)
	c.Redis.ConnMaxIdleTime = env.intVal("REDIS_CONN_MAX_IDLE_TIME", c.Redis.ConnMaxIdleTime)
	c.Redis.MaintNotifications = env.boolVal("REDIS_MAINT_NOTIFICATIONS", c.Redis.MaintNotifications)

	// ─── ClickHouse ───
	if v, ok := lookup("CLICKHOUSE_HOST"); ok {
		c.ClickHouse.Hosts = splitAddresses(v)
		c.ClickHouse.Enabled = true
	}
	c.ClickHouse.Enabled = env.boolVal("CLICKHOUSE_ENABLED", c.ClickHouse.Enabled)
	c.ClickHouse.Username = env.str("CLICKHOUSE_USERNAME", c.ClickHouse.Username)
	c.ClickHouse.Password = env.str("CLICKHOUSE_PASSWORD", c.ClickHouse.Password)
	c.ClickHouse.Database = env.str("CLICKHOUSE_NAME", c.ClickHouse.Database)
	c.ClickHouse.MaxIdleConn = env.intVal("CLICKHOUSE_MAX_IDLE_CONN", c.ClickHouse.MaxIdleConn)
	c.ClickHouse.MaxOpenConn = env.intVal("CLICKHOUSE_MAX_OPEN_CONN", c.ClickHouse.MaxOpenConn)
	c.ClickHouse.ConnMaxLifetime = env.intVal("CLICKHOUSE_CONN_MAX_LIFETIME", c.ClickHouse.ConnMaxLifetime)
	c.ClickHouse.DialTimeout = env.intVal("CLICKHOUSE_DIAL_TIMEOUT", c.ClickHouse.DialTimeout)
	if raw := env.str("CLICKHOUSE_BLOCK_BUFFER_SIZE", ""); strings.TrimSpace(raw) != "" {
		if size, err := strconv.ParseUint(raw, 10, 8); err == nil {
			c.ClickHouse.BlockBufferSize = uint8(size)
		} else {
			log.Printf("[Config] invalid CLICKHOUSE_BLOCK_BUFFER_SIZE value %q, using fallback\n", raw)
		}
	}

	// ─── Log ───
	c.Log.Level = env.str("LOG_LEVEL", c.Log.Level)
	c.Log.Format = env.str("LOG_FORMAT", c.Log.Format)
	c.Log.Output = env.str("LOG_OUTPUT", c.Log.Output)
	c.Log.FilePath = env.str("LOG_FILE_PATH", c.Log.FilePath)
	c.Log.MaxSize = env.intVal("LOG_MAX_SIZE", c.Log.MaxSize)
	c.Log.MaxAge = env.intVal("LOG_MAX_AGE", c.Log.MaxAge)
	c.Log.MaxBackups = env.intVal("LOG_MAX_BACKUPS", c.Log.MaxBackups)
	c.Log.Compress = env.boolVal("LOG_COMPRESS", c.Log.Compress)

	// ─── OTel ───
	protocol := strings.TrimSpace(env.str("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", ""))
	if protocol == "" {
		protocol = strings.TrimSpace(env.str("OTEL_EXPORTER_OTLP_PROTOCOL", ""))
	}
	if protocol == "" {
		protocol = c.Otel.ExportProtocol
	}
	c.Otel.ExportProtocol = strings.ToLower(strings.TrimSpace(protocol))
	c.Otel.SamplingRate = env.float64Val("OTEL_SAMPLING_RATE", c.Otel.SamplingRate)
	c.Otel.TracerName = env.str("OTEL_TRACER_NAME", c.Otel.TracerName)

	// ─── SmartDNS ───
	c.SmartDNS.Enabled = env.boolVal("SMARTDNS_ENABLED", c.SmartDNS.Enabled)
	c.SmartDNS.ListenAddr = env.str("SMARTDNS_LISTEN_ADDR", c.SmartDNS.ListenAddr)
	c.SmartDNS.BinaryPath = env.str("SMARTDNS_BINARY_PATH", c.SmartDNS.BinaryPath)
	c.SmartDNS.EmbeddedName = env.str("SMARTDNS_EMBEDDED_NAME", c.SmartDNS.EmbeddedName)
	c.SmartDNS.DataDir = env.str("SMARTDNS_DATA_DIR", c.SmartDNS.DataDir)

	// ─── Worker ───
	c.Worker.Concurrency = env.intVal("WORKER_CONCURRENCY", c.Worker.Concurrency)
	c.Worker.StrictPriority = env.boolVal("WORKER_STRICT_PRIORITY", c.Worker.StrictPriority)
	c.Worker.Queues = envList(env, "WORKER_QUEUES", c.Worker.Queues)
}

func redactConfig(c *Model) Model {
	const redacted = "[redacted]"
	safe := *c
	safe.App.SessionSecret = redacted
	safe.Database.Password = redacted
	safe.Database.Replicas = append([]DatabaseReplicaConfig(nil), c.Database.Replicas...)
	for i := range safe.Database.Replicas {
		safe.Database.Replicas[i].Password = redacted
	}
	safe.Redis.Password = redacted
	safe.ClickHouse.Password = redacted
	return safe
}

// printConfig logs a redacted copy without altering the active configuration.
func printConfig(c *Model) {
	safe := redactConfig(c)
	configJSON, err := json.MarshalIndent(safe, "", "  ")
	if err != nil {
		log.Printf("[Config] failed to marshal config: %v\n", err)
		return
	}
	log.Printf("[Config] loaded configuration:\n%s\n", string(configJSON))
}
