// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package config

import "time"

// Model holds the immutable startup configuration loaded from YAML and environment variables.
type Model struct {
	EnableWebShell bool             `mapstructure:"enable_webshell"`
	App            AppConfig        `mapstructure:"app"`
	Database       DatabaseConfig   `mapstructure:"database"`
	Redis          RedisConfig      `mapstructure:"redis"`
	Log            LogConfig        `mapstructure:"log"`
	Scheduler      SchedulerConfig  `mapstructure:"scheduler"`
	Worker         WorkerConfig     `mapstructure:"worker"`
	ClickHouse     ClickHouseConfig `mapstructure:"clickhouse"`
	Otel           OtelConfig       `mapstructure:"otel"`
	SmartDNS       SmartDNSConfig   `mapstructure:"smartdns"`

	OFCTwoHopGroup      string               `mapstructure:"ofc_two_hop_group"`
	OFCThreeHopGroup    string               `mapstructure:"ofc_three_hop_group"`
	OFCProbeGroup       string               `mapstructure:"ofc_probe_group"`
	OFCAdaptiveTopology bool                 `mapstructure:"ofc_adaptive_topology"`
	OFCFillGroups       []OFCFillGroupConfig `mapstructure:"ofc_fill_groups"`
	OFCBackboneLinks    []OFCBackboneLink    `mapstructure:"ofc_backbone_links"`
	OFCHTTPGroups       []OFCHTTPGroupConfig `mapstructure:"ofc_http_groups"`
}

// OFCHTTPGroupConfig authorizes public HTTP cache sharing for selected sites.
type OFCHTTPGroupConfig struct {
	NetworkGroup string   `mapstructure:"network_group"`
	RouteIDs     []uint64 `mapstructure:"route_ids"`
	Generation   uint64   `mapstructure:"generation"`
}

// OFCBackboneLink explicitly authorizes one pair of public Edge endpoints.
type OFCBackboneLink struct {
	Left  OFCBackboneEndpoint `mapstructure:"left"`
	Right OFCBackboneEndpoint `mapstructure:"right"`
}

// OFCBackboneEndpoint pins an Edge identity to its authorized network group.
type OFCBackboneEndpoint struct {
	NodeID       string `mapstructure:"node_id"`
	NetworkGroup string `mapstructure:"network_group"`
}

// OFCFillGroupConfig lists eligible owner candidates in one Edge network group.
type OFCFillGroupConfig struct {
	NetworkGroup string   `mapstructure:"network_group"`
	Owners       []string `mapstructure:"owners"`
}

// AppConfig 应用基本配置。
type AppConfig struct {
	AppName                 string `mapstructure:"app_name"`
	Env                     string `mapstructure:"env"`
	Addr                    string `mapstructure:"addr"`
	NodeID                  int64  `mapstructure:"node_id"`
	APIPrefix               string `mapstructure:"api_prefix"`
	GracefulShutdownTimeout int    `mapstructure:"graceful_shutdown_timeout"`
	SessionCookieName       string `mapstructure:"session_cookie_name"`
	SessionSecret           string `mapstructure:"session_secret"`
	SessionDomain           string `mapstructure:"session_domain"`
	SessionAge              int    `mapstructure:"session_age"`
	SessionHTTPOnly         bool   `mapstructure:"session_http_only"`
	SessionSecure           bool   `mapstructure:"session_secure"`
}

// IsProduction 检查当前环境是否为生产环境。
func (a *AppConfig) IsProduction() bool {
	return a.Env == "production"
}

// DatabaseConfig 数据库配置。
type DatabaseConfig struct {
	Enabled                bool                    `mapstructure:"enabled"`
	SQLitePath             string                  `mapstructure:"sqlite_path"` // PostgreSQL 禁用时的 SQLite 文件路径
	Host                   string                  `mapstructure:"host"`
	Port                   int                     `mapstructure:"port"`
	Username               string                  `mapstructure:"username"`
	Password               string                  `mapstructure:"password"`
	Database               string                  `mapstructure:"database"`
	MaxIdleConn            int                     `mapstructure:"max_idle_conn"`
	MaxOpenConn            int                     `mapstructure:"max_open_conn"`
	ConnMaxLifetime        int                     `mapstructure:"conn_max_lifetime"`
	ConnMaxIdleTime        int                     `mapstructure:"conn_max_idle_time"`
	LogLevel               string                  `mapstructure:"log_level"`
	SSLMode                string                  `mapstructure:"ssl_mode"`
	TimeZone               string                  `mapstructure:"time_zone"`
	ApplicationName        string                  `mapstructure:"application_name"`
	SearchPath             string                  `mapstructure:"search_path"`
	PreferSimpleProtocol   bool                    `mapstructure:"prefer_simple_protocol"`
	StatementCacheCapacity int                     `mapstructure:"statement_cache_capacity"`
	DefaultQueryExecMode   string                  `mapstructure:"default_query_exec_mode"`
	Replicas               []DatabaseReplicaConfig `mapstructure:"replicas"`
	SlowThreshold          time.Duration           `mapstructure:"slow_threshold"`
}

// DatabaseReplicaConfig 只读副本配置。
type DatabaseReplicaConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
}

// ClickHouseConfig ClickHouse 原生客户端配置。
// 连接池 / block_buffer 默认值按小型控制面主机（如 3c6g）收敛，见 applyClickHouseDefaults。
type ClickHouseConfig struct {
	Enabled         bool     `mapstructure:"enabled"`
	Hosts           []string `mapstructure:"hosts"`
	Username        string   `mapstructure:"username"`
	Password        string   `mapstructure:"password"`
	Database        string   `mapstructure:"database"`
	MaxIdleConn     int      `mapstructure:"max_idle_conn"`     // 默认 8
	MaxOpenConn     int      `mapstructure:"max_open_conn"`     // 默认 16
	ConnMaxLifetime int      `mapstructure:"conn_max_lifetime"` // 秒
	DialTimeout     int      `mapstructure:"dial_timeout"`      // 秒
	BlockBufferSize uint8    `mapstructure:"block_buffer_size"` // 默认 32
}

// RedisConfig Redis配置。
type RedisConfig struct {
	Enabled            bool     `mapstructure:"enabled"`
	Addrs              []string `mapstructure:"addrs"`
	Username           string   `mapstructure:"username"`
	Password           string   `mapstructure:"password"`
	DB                 int      `mapstructure:"db"`
	ClusterMode        bool     `mapstructure:"cluster_mode"`
	MasterName         string   `mapstructure:"master_name"`
	KeyPrefix          string   `mapstructure:"key_prefix"`
	PoolSize           int      `mapstructure:"pool_size"`
	MinIdleConn        int      `mapstructure:"min_idle_conn"`
	DialTimeout        int      `mapstructure:"dial_timeout"`
	ReadTimeout        int      `mapstructure:"read_timeout"`
	WriteTimeout       int      `mapstructure:"write_timeout"`
	MaxRetries         int      `mapstructure:"max_retries"`
	PoolTimeout        int      `mapstructure:"pool_timeout"`
	ConnMaxIdleTime    int      `mapstructure:"conn_max_idle_time"`
	MaintNotifications bool     `mapstructure:"maint_notifications"`
}

// LogConfig 日志配置。
type LogConfig struct {
	Level      string `mapstructure:"level"`
	Format     string `mapstructure:"format"`
	Output     string `mapstructure:"output"`
	FilePath   string `mapstructure:"file_path"`
	MaxSize    int    `mapstructure:"max_size"`
	MaxAge     int    `mapstructure:"max_age"`
	MaxBackups int    `mapstructure:"max_backups"`
	Compress   bool   `mapstructure:"compress"`
}

// SchedulerConfig 定时任务配置。
type SchedulerConfig struct{}

// WorkerConfig 工作配置。
type WorkerConfig struct {
	Concurrency    int           `mapstructure:"concurrency"`
	StrictPriority bool          `mapstructure:"strict_priority"`
	Queues         []QueueConfig `mapstructure:"queues"`
}

// QueueConfig 队列配置。
type QueueConfig struct {
	Name     string `mapstructure:"name"`
	Priority int    `mapstructure:"priority"`
}

// OtelConfig OpenTelemetry 配置。
type OtelConfig struct {
	ExportProtocol string  `mapstructure:"export_protocol"`
	SamplingRate   float64 `mapstructure:"sampling_rate"`
	TracerName     string  `mapstructure:"tracer_name"`
}

// SmartDNSConfig SmartDNS 内置解析服务启动配置。
type SmartDNSConfig struct {
	Enabled      bool   `mapstructure:"enabled"`
	ListenAddr   string `mapstructure:"listen_addr"`
	BinaryPath   string `mapstructure:"binary_path"`
	EmbeddedName string `mapstructure:"embedded_name"`
	DataDir      string `mapstructure:"data_dir"`
}
