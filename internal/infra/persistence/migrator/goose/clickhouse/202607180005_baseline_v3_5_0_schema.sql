-- +goose Up
-- OpenFlare v3.5.0 baseline schema (ClickHouse).
-- Squashed from 202606190001_create_user_access_logs.sql through 202607180005_access_log_cache_status.sql.

CREATE TABLE IF NOT EXISTS of_access_log_hourly (`node_id` String, `hour` DateTime('UTC'), `host` String, `request_count` UInt64, `error_count` UInt64, `bytes_sent` UInt64, `request_length` UInt64) ENGINE = SummingMergeTree PARTITION BY toYYYYMM(hour) ORDER BY (node_id, hour, host) TTL hour + toIntervalDay(90) SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS of_node_access_logs (`id` UInt64, `node_id` String, `logged_at` DateTime64(3, 'UTC'), `remote_addr` String, `region` String, `host` String, `path` String, `status_code` Int32, `created_at` DateTime64(3, 'UTC'), `bytes_sent` UInt64, `request_length` UInt64 DEFAULT 0, `request_time_ms` UInt32 DEFAULT 0, `user_agent` String DEFAULT '', `cache_status` String DEFAULT '') ENGINE = MergeTree PARTITION BY toYYYYMM(logged_at) ORDER BY (node_id, logged_at, remote_addr, host, path, status_code) TTL toDateTime(logged_at) + toIntervalDay(90) SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS of_node_edge_health (`id` UInt64, `node_id` String, `captured_at` DateTime64(3, 'UTC'), `status` LowCardinality(String), `connections` Int64, `created_at` DateTime64(3, 'UTC')) ENGINE = MergeTree PARTITION BY toYYYYMM(captured_at) ORDER BY (node_id, captured_at, id) TTL toDateTime(captured_at) + toIntervalDay(30) SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS of_node_metric_capacity_hourly (`node_id` String, `hour` DateTime, `cpu_usage_sum` SimpleAggregateFunction(sum, Float64), `cpu_usage_count` SimpleAggregateFunction(sum, UInt64), `memory_usage_sum` SimpleAggregateFunction(sum, Float64), `memory_usage_count` SimpleAggregateFunction(sum, UInt64), `network_rx_min` SimpleAggregateFunction(min, Int64), `network_rx_max` SimpleAggregateFunction(max, Int64), `network_tx_min` SimpleAggregateFunction(min, Int64), `network_tx_max` SimpleAggregateFunction(max, Int64), `disk_read_min` SimpleAggregateFunction(min, Int64), `disk_read_max` SimpleAggregateFunction(max, Int64), `disk_write_min` SimpleAggregateFunction(min, Int64), `disk_write_max` SimpleAggregateFunction(max, Int64)) ENGINE = AggregatingMergeTree PARTITION BY toYYYYMM(hour) ORDER BY (node_id, hour) TTL hour + toIntervalDay(30) SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS of_node_metric_snapshots (`id` UInt64, `node_id` String, `captured_at` DateTime64(3, 'UTC'), `cpu_usage_percent` Float64, `memory_used_bytes` Int64, `memory_total_bytes` Int64, `storage_used_bytes` Int64, `storage_total_bytes` Int64, `disk_read_bytes` Int64, `disk_write_bytes` Int64, `network_rx_bytes` Int64, `network_tx_bytes` Int64, `created_at` DateTime64(3, 'UTC')) ENGINE = MergeTree PARTITION BY toYYYYMM(captured_at) ORDER BY (node_id, captured_at, id) TTL toDateTime(captured_at) + toIntervalDay(30) SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS of_node_obs_frpc (`id` UInt64, `node_id` String, `captured_at` DateTime64(3, 'UTC'), `tunnel_status` String, `connected_relays_count` Int32, `created_at` DateTime64(3, 'UTC')) ENGINE = MergeTree PARTITION BY toYYYYMM(captured_at) ORDER BY (node_id, captured_at, id) TTL toDateTime(captured_at) + toIntervalDay(30) SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS of_node_obs_frps (`id` UInt64, `node_id` String, `captured_at` DateTime64(3, 'UTC'), `frps_connections` Int32, `frps_proxy_count` Int32, `frps_client_count` Int32, `frps_proxies` String, `created_at` DateTime64(3, 'UTC')) ENGINE = MergeTree PARTITION BY toYYYYMM(captured_at) ORDER BY (node_id, captured_at, id) TTL toDateTime(captured_at) + toIntervalDay(30) SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS w_user_access_logs (`id` UInt64, `user_id` UInt64, `path` String, `method` String, `ip` String, `user_agent` String, `headers` String, `status` Int32, `latency` Int64, `created_at` DateTime) ENGINE = MergeTree PARTITION BY toYYYYMM(created_at) ORDER BY (created_at, ip, user_id) TTL created_at + toIntervalDay(180) SETTINGS index_granularity = 8192;

CREATE MATERIALIZED VIEW IF NOT EXISTS of_access_log_hourly_mv TO of_access_log_hourly (`node_id` String, `hour` DateTime('UTC'), `host` String, `request_count` UInt64, `error_count` UInt64, `bytes_sent` UInt64, `request_length` UInt64) AS SELECT node_id, toStartOfHour(logged_at) AS hour, host, toUInt64(count()) AS request_count, toUInt64(countIf(status_code >= 500)) AS error_count, sum(bytes_sent) AS bytes_sent, sum(request_length) AS request_length FROM of_node_access_logs GROUP BY node_id, hour, host;

CREATE MATERIALIZED VIEW IF NOT EXISTS of_node_metric_capacity_hourly_mv TO of_node_metric_capacity_hourly (`node_id` String, `hour` DateTime('UTC'), `cpu_usage_sum` Float64, `cpu_usage_count` UInt64, `memory_usage_sum` Float64, `memory_usage_count` UInt64, `network_rx_min` Int64, `network_rx_max` Int64, `network_tx_min` Int64, `network_tx_max` Int64, `disk_read_min` Int64, `disk_read_max` Int64, `disk_write_min` Int64, `disk_write_max` Int64) AS SELECT node_id, toStartOfHour(captured_at) AS hour, sum(cpu_usage_percent) AS cpu_usage_sum, toUInt64(count()) AS cpu_usage_count, sum(if(memory_total_bytes > 0, (memory_used_bytes * 100.) / memory_total_bytes, 0)) AS memory_usage_sum, toUInt64(countIf(memory_total_bytes > 0)) AS memory_usage_count, min(network_rx_bytes) AS network_rx_min, max(network_rx_bytes) AS network_rx_max, min(network_tx_bytes) AS network_tx_min, max(network_tx_bytes) AS network_tx_max, min(disk_read_bytes) AS disk_read_min, max(disk_read_bytes) AS disk_read_max, min(disk_write_bytes) AS disk_write_min, max(disk_write_bytes) AS disk_write_max FROM of_node_metric_snapshots GROUP BY node_id, hour;

-- +goose Down
DROP VIEW IF EXISTS of_node_metric_capacity_hourly_mv;
DROP VIEW IF EXISTS of_access_log_hourly_mv;
DROP TABLE IF EXISTS w_user_access_logs;
DROP TABLE IF EXISTS of_node_obs_frps;
DROP TABLE IF EXISTS of_node_obs_frpc;
DROP TABLE IF EXISTS of_node_metric_snapshots;
DROP TABLE IF EXISTS of_node_metric_capacity_hourly;
DROP TABLE IF EXISTS of_node_edge_health;
DROP TABLE IF EXISTS of_node_access_logs;
DROP TABLE IF EXISTS of_access_log_hourly;
