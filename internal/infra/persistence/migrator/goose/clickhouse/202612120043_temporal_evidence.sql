-- +goose Up
CREATE TABLE IF NOT EXISTS of_temporal_evidence (
    evidence_id String,
    logged_at DateTime64(6, 'UTC'),
    started_at_unix_us Int64,
    available_at_unix_us Int64,
    site_route_id UInt64,
    host String,
    remote_addr String,
    node_id String,
    scenario String,
    scenario_version String,
    event_count Int32,
    request_ids String,
    CONSTRAINT temporal_identity CHECK length(evidence_id) = 64
        AND started_at_unix_us > 0 AND available_at_unix_us >= started_at_unix_us
        AND site_route_id BETWEEN 1 AND 9223372036854775807,
    CONSTRAINT temporal_source CHECK length(host) BETWEEN 1 AND 253
        AND length(remote_addr) BETWEEN 1 AND 45 AND length(node_id) BETWEEN 1 AND 64,
    CONSTRAINT temporal_report CHECK length(scenario) BETWEEN 1 AND 128
        AND length(scenario_version) BETWEEN 1 AND 64 AND event_count > 1
        AND length(request_ids) BETWEEN 65 AND 527,
    INDEX idx_temporal_time logged_at TYPE minmax GRANULARITY 1
) ENGINE = MergeTree PARTITION BY toYYYYMM(logged_at) ORDER BY (remote_addr, logged_at, evidence_id);

-- +goose Down
DROP TABLE of_temporal_evidence;
