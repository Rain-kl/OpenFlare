// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mapLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoadYAMLAndEnvPrecedence(t *testing.T) {
	yamlPath := filepath.Join(t.TempDir(), "config.yaml")
	yamlBody := `
app:
  app_name: "FromYAML"
  addr: "127.0.0.1:4000"
  session_age: 3600
database:
  enabled: true
  host: "db.internal"
  port: 5432
`
	if err := os.WriteFile(yamlPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}

	cfg, err := Load(LoadOptions{
		ConfigPath: yamlPath,
		LookupEnv: mapLookup(map[string]string{
			"APP_ADDR":    "0.0.0.0:8080",
			"DB_PORT":     "15432",
			"REDIS_ADDR":  "redis.internal:6379",
			"APP_NODE_ID": "42",
		}),
		TestMode: false,
	})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.App.AppName != "FromYAML" {
		t.Fatalf("AppName = %q, want %q", cfg.App.AppName, "FromYAML")
	}
	if cfg.App.Addr != "0.0.0.0:8080" {
		t.Fatalf("Addr = %q, want %q", cfg.App.Addr, "0.0.0.0:8080")
	}
	if cfg.App.NodeID != 42 {
		t.Fatalf("NodeID = %d, want 42", cfg.App.NodeID)
	}
	if !cfg.Database.Enabled || cfg.Database.Port != 15432 {
		t.Fatalf("Database = %+v, want enabled=true port=15432", cfg.Database)
	}
	if !cfg.Redis.Enabled || len(cfg.Redis.Addrs) != 1 || cfg.Redis.Addrs[0] != "redis.internal:6379" {
		t.Fatalf("Redis = %+v, want enabled with REDIS_ADDR", cfg.Redis)
	}
	if len(cfg.Worker.Queues) != 3 {
		t.Fatalf("default Worker.Queues len = %d, want 3", len(cfg.Worker.Queues))
	}
}

func TestLoadExtendedEnvironmentMatchesYAML(t *testing.T) {
	yamlPath := filepath.Join(t.TempDir(), "config.yaml")
	yamlBody := `
database:
  conn_max_lifetime: 900
  conn_max_idle_time: 120
  application_name: replica-reader
  search_path: private
  prefer_simple_protocol: true
  statement_cache_capacity: 64
  default_query_exec_mode: exec
  slow_threshold: 75ms
  replicas:
    - host: replica.internal
      port: 15432
      username: reader
redis:
  enabled: false
  addrs: ["redis-1:6379", "redis-2:6379"]
  cluster_mode: true
  master_name: primary
  min_idle_conn: 4
  dial_timeout: 6
  read_timeout: 5
  write_timeout: 7
  max_retries: 2
  pool_timeout: 8
  conn_max_idle_time: 60
clickhouse:
  enabled: false
  hosts: ["ch-1:9000", "ch-2:9000"]
  max_idle_conn: 3
  max_open_conn: 7
  conn_max_lifetime: 900
  dial_timeout: 6
  block_buffer_size: 48
log:
  file_path: ./audit/server.log
  max_size: 45
  max_age: 4
  max_backups: 3
  compress: true
worker:
  queues:
    - name: ingest
      priority: 2
`
	if err := os.WriteFile(yamlPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	want, err := Load(LoadOptions{ConfigPath: yamlPath, LookupEnv: mapLookup(nil)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Load(LoadOptions{
		ConfigPath: filepath.Join(t.TempDir(), "missing.yaml"),
		LookupEnv: mapLookup(map[string]string{
			"DB_CONN_MAX_LIFETIME":         "900",
			"DB_CONN_MAX_IDLE_TIME":        "120",
			"DB_APPLICATION_NAME":          "replica-reader",
			"DB_SEARCH_PATH":               "private",
			"DB_PREFER_SIMPLE_PROTOCOL":    "true",
			"DB_STATEMENT_CACHE_CAPACITY":  "64",
			"DB_DEFAULT_QUERY_EXEC_MODE":   "exec",
			"DB_SLOW_THRESHOLD":            "75ms",
			"DB_REPLICAS":                  `[{"host":"replica.internal","port":15432,"username":"reader"}]`,
			"REDIS_ADDR":                   "redis-1:6379, redis-2:6379",
			"REDIS_ENABLED":                "false",
			"REDIS_CLUSTER_MODE":           "true",
			"REDIS_MASTER_NAME":            "primary",
			"REDIS_MIN_IDLE_CONN":          "4",
			"REDIS_DIAL_TIMEOUT":           "6",
			"REDIS_READ_TIMEOUT":           "5",
			"REDIS_WRITE_TIMEOUT":          "7",
			"REDIS_MAX_RETRIES":            "2",
			"REDIS_POOL_TIMEOUT":           "8",
			"REDIS_CONN_MAX_IDLE_TIME":     "60",
			"CLICKHOUSE_HOST":              "ch-1:9000, ch-2:9000",
			"CLICKHOUSE_ENABLED":           "false",
			"CLICKHOUSE_MAX_IDLE_CONN":     "3",
			"CLICKHOUSE_MAX_OPEN_CONN":     "7",
			"CLICKHOUSE_CONN_MAX_LIFETIME": "900",
			"CLICKHOUSE_DIAL_TIMEOUT":      "6",
			"CLICKHOUSE_BLOCK_BUFFER_SIZE": "48",
			"LOG_FILE_PATH":                "./audit/server.log",
			"LOG_MAX_SIZE":                 "45",
			"LOG_MAX_AGE":                  "4",
			"LOG_MAX_BACKUPS":              "3",
			"LOG_COMPRESS":                 "true",
			"WORKER_QUEUES":                `[{"name":"ingest","priority":2}]`,
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("environment config %+v differs from YAML config %+v", redactConfig(got), redactConfig(want))
	}

	got, err = Load(LoadOptions{
		ConfigPath: yamlPath,
		LookupEnv: mapLookup(map[string]string{
			"DB_SLOW_THRESHOLD":            "75",
			"DB_REPLICAS":                  `{"host":"other.internal"}`,
			"CLICKHOUSE_BLOCK_BUFFER_SIZE": "256",
			"WORKER_QUEUES":                `null`,
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("invalid environment overrides changed YAML config: %+v", redactConfig(got))
	}
}

func TestLoadPostgresIdleConnections(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		env  map[string]string
		want int
	}{
		{name: "environment only", env: map[string]string{"DB_HOST": "postgres"}, want: 16},
		{name: "explicit YAML zero", yaml: "database:\n  enabled: true\n  max_idle_conn: 0\n", want: 0},
		{name: "explicit YAML limit", yaml: "database:\n  enabled: true\n  max_idle_conn: 4\n", want: 4},
		{
			name: "environment zero overrides YAML",
			yaml: "database:\n  enabled: true\n  max_idle_conn: 4\n",
			env:  map[string]string{"DB_MAX_IDLE_CONN": "0"},
			want: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			if tc.yaml != "" {
				if err := os.WriteFile(configPath, []byte(tc.yaml), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := Load(LoadOptions{ConfigPath: configPath, LookupEnv: mapLookup(tc.env)})
			if err != nil {
				t.Fatal(err)
			}
			if !cfg.Database.Enabled || cfg.Database.MaxIdleConn != tc.want {
				t.Fatalf("Database.Enabled = %t, MaxIdleConn = %d, want true, %d",
					cfg.Database.Enabled, cfg.Database.MaxIdleConn, tc.want)
			}
		})
	}
}

func TestLoadTestModeIsolatesExternalServices(t *testing.T) {
	yamlPath := filepath.Join(t.TempDir(), "config.yaml")
	yamlBody := `
database:
  enabled: true
  host: "db.internal"
redis:
  enabled: true
  addrs: ["127.0.0.1:6379"]
smartdns:
  enabled: true
clickhouse:
  enabled: true
`
	if err := os.WriteFile(yamlPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}

	cfg, err := Load(LoadOptions{
		ConfigPath: yamlPath,
		LookupEnv:  mapLookup(map[string]string{}),
		TestMode:   true,
	})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Database.Enabled || cfg.Database.SQLitePath != ":memory:" {
		t.Fatalf("Database in TestMode = %+v, want disabled + :memory:", cfg.Database)
	}
	if cfg.Redis.Enabled || cfg.SmartDNS.Enabled || cfg.ClickHouse.Enabled {
		t.Fatalf("external services should be disabled in TestMode: redis=%v smartdns=%v ch=%v",
			cfg.Redis.Enabled, cfg.SmartDNS.Enabled, cfg.ClickHouse.Enabled)
	}
}

func TestLoadInvalidYAMLReturnsError(t *testing.T) {
	yamlPath := filepath.Join(t.TempDir(), "broken.yaml")
	if err := os.WriteFile(yamlPath, []byte("app:\n  addr: [unclosed"), 0o600); err != nil {
		t.Fatalf("write broken config: %v", err)
	}

	if _, err := Load(LoadOptions{
		ConfigPath: yamlPath,
		LookupEnv:  mapLookup(nil),
		TestMode:   true,
	}); err == nil {
		t.Fatal("Load() = nil, want parse error for invalid YAML")
	}
}

func TestApplyDefaultsAppAddr(t *testing.T) {
	cfg := &Model{}
	applyDefaults(cfg)

	if cfg.App.Addr != ":3000" {
		t.Fatalf("App.Addr = %q, want %q", cfg.App.Addr, ":3000")
	}

	custom := &Model{App: AppConfig{Addr: "127.0.0.1:8080"}}
	applyDefaults(custom)

	if custom.App.Addr != "127.0.0.1:8080" {
		t.Fatalf("App.Addr = %q, want %q", custom.App.Addr, "127.0.0.1:8080")
	}
}

func TestApplyClickHouseDefaultsRespectsDisabledConfig(t *testing.T) {
	cfg := &Model{ClickHouse: ClickHouseConfig{Enabled: false}}
	applyDefaults(cfg)
	applyTestModeOverrides(cfg, mapLookup(map[string]string{"CLICKHOUSE_ENABLED": "true"}))

	if cfg.ClickHouse.Enabled {
		t.Fatal("ClickHouse must stay disabled when config does not enable it")
	}
}

func TestApplyClickHouseDefaultsEnablesWhenConfigured(t *testing.T) {
	cfg := &Model{ClickHouse: ClickHouseConfig{Enabled: true}}
	applyDefaults(cfg)
	applyTestModeOverrides(cfg, mapLookup(map[string]string{"CLICKHOUSE_ENABLED": "true"}))

	if !cfg.ClickHouse.Enabled {
		t.Fatal("ClickHouse must stay enabled when explicitly configured")
	}
	if cfg.ClickHouse.Database != "openflare" {
		t.Fatalf("database default not applied: %q", cfg.ClickHouse.Database)
	}
	if len(cfg.ClickHouse.Hosts) != 1 || cfg.ClickHouse.Hosts[0] != "127.0.0.1:9000" {
		t.Fatalf("hosts default not applied: %v", cfg.ClickHouse.Hosts)
	}
}

func TestOTLPProtocolPrecedence(t *testing.T) {
	for _, tt := range []struct{ name, signal, general, configured, want string }{
		{name: "default"},
		{name: "yaml", configured: "http/protobuf", want: "http/protobuf"},
		{name: "general", general: "http/protobuf", configured: "grpc", want: "http/protobuf"},
		{name: "signal", signal: " HTTP/PROTOBUF ", general: "grpc", want: "http/protobuf"},
		{name: "empty_signal", signal: " ", general: "grpc", configured: "http/protobuf", want: "grpc"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Model{Otel: OtelConfig{ExportProtocol: tt.configured}}
			applyEnvOverrides(cfg, mapLookup(map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": tt.signal,
				"OTEL_EXPORTER_OTLP_PROTOCOL":        tt.general,
			}))
			if cfg.Otel.ExportProtocol != tt.want {
				t.Errorf("OTLP protocol = %q, want %q", cfg.Otel.ExportProtocol, tt.want)
			}
		})
	}
}

func TestRedactConfigPreservesOriginalAndMasksSecrets(t *testing.T) {
	orig := &Model{
		App: AppConfig{SessionSecret: "top-secret"},
		Database: DatabaseConfig{
			Password: "db-secret",
			Replicas: []DatabaseReplicaConfig{{Host: "r1", Password: "rep-secret"}},
		},
		Redis:      RedisConfig{Password: "redis-secret"},
		ClickHouse: ClickHouseConfig{Password: "ch-secret"},
	}

	safe := redactConfig(orig)
	if safe.App.SessionSecret != "[redacted]" ||
		safe.Database.Password != "[redacted]" ||
		safe.Database.Replicas[0].Password != "[redacted]" ||
		safe.Redis.Password != "[redacted]" ||
		safe.ClickHouse.Password != "[redacted]" {
		t.Fatalf("secrets were not redacted: %+v", safe)
	}
	if orig.App.SessionSecret != "top-secret" || orig.Database.Replicas[0].Password != "rep-secret" {
		t.Fatal("redactConfig mutated original config")
	}
}

func TestLoadProductionRejectsPlaceholderSessionSecret(t *testing.T) {
	yamlPath := filepath.Join(t.TempDir(), "prod.yaml")
	if err := os.WriteFile(yamlPath, []byte("app:\n  env: production\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	for _, secret := range []string{"", "<uniq-random-string>", "change-me-to-a-random-string-in-production", "changeme"} {
		if _, err := Load(LoadOptions{
			ConfigPath: yamlPath,
			LookupEnv: mapLookup(map[string]string{
				"APP_SESSION_SECRET": secret,
			}),
		}); err == nil {
			t.Fatalf("Load() succeeded in production with placeholder session_secret %q, want error", secret)
		}
	}
}

func TestLoadDemoModeDefaultsEnvAndWebShellOverride(t *testing.T) {
	defaultCfg, err := Load(LoadOptions{
		ConfigPath: filepath.Join(t.TempDir(), "missing.yaml"),
		LookupEnv:  mapLookup(nil),
	})
	if err != nil {
		t.Fatalf("Load() default error = %v", err)
	}
	if defaultCfg.DemoMode {
		t.Fatal("DemoMode = true by default, want false")
	}

	yamlPath := filepath.Join(t.TempDir(), "demo.yaml")
	if err := os.WriteFile(yamlPath, []byte("demo_mode: true\nenable_webshell: true\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	yamlCfg, err := Load(LoadOptions{
		ConfigPath: yamlPath,
		LookupEnv:  mapLookup(nil),
	})
	if err != nil {
		t.Fatalf("Load() yaml error = %v", err)
	}
	if !yamlCfg.DemoMode {
		t.Fatal("DemoMode = false from YAML, want true")
	}
	if yamlCfg.EnableWebShell {
		t.Fatal("EnableWebShell = true when DemoMode is true, want false")
	}

	envCfg, err := Load(LoadOptions{
		ConfigPath: filepath.Join(t.TempDir(), "missing.yaml"),
		LookupEnv: mapLookup(map[string]string{
			"DEMO_MODE":       "true",
			"ENABLE_WEBSHELL": "true",
		}),
	})
	if err != nil {
		t.Fatalf("Load() env error = %v", err)
	}
	if !envCfg.DemoMode {
		t.Fatal("DemoMode = false from DEMO_MODE=true, want true")
	}
	if envCfg.EnableWebShell {
		t.Fatal("EnableWebShell = true when DEMO_MODE=true, want false")
	}
}
