// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package config

import (
	"os"
	"path/filepath"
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
