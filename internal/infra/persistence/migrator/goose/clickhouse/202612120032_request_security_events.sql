-- +goose Up
ALTER TABLE of_node_access_logs
    ADD COLUMN IF NOT EXISTS detection_count Int16 DEFAULT 0,
    ADD COLUMN IF NOT EXISTS detections_truncated Int16 DEFAULT 0,
    ADD CONSTRAINT IF NOT EXISTS valid_detection_count CHECK detection_count BETWEEN 0 AND 32
        AND detections_truncated IN (0,1) AND (request_id != '' OR (detection_count = 0 AND detections_truncated = 0));

CREATE TABLE IF NOT EXISTS of_request_security_events (
    event_id String,
    access_log_id UInt64,
    request_id String,
    node_id String,
    logged_at DateTime64(6, 'UTC'),
    ordinal Int16,
    flow_id Int64,
    flow_node_id String,
    reason String,
    attack_group_id Nullable(Int64),
    rule_id Nullable(UInt32),
    rule_level String,
    CONSTRAINT event_identity CHECK match(event_id,'^[0-9a-f]{32}$') AND event_id != '00000000000000000000000000000000'
        AND match(request_id,'^[0-9a-f]{32}$') AND request_id != '00000000000000000000000000000000' AND event_id != request_id,
    CONSTRAINT event_parent CHECK access_log_id BETWEEN 1 AND 9223372036854775807 AND length(node_id) BETWEEN 1 AND 64
        AND ordinal BETWEEN 1 AND 32 AND flow_id >= 0 AND ifNull(attack_group_id,0) >= 0,
    CONSTRAINT event_bounds CHECK length(flow_node_id) <= 128 AND length(reason) <= 48 AND length(rule_level) <= 16,
    INDEX idx_request_events_parent access_log_id TYPE bloom_filter(0.001) GRANULARITY 1
) ENGINE = MergeTree PARTITION BY toYYYYMM(logged_at) ORDER BY (event_id, logged_at, access_log_id, ordinal);

-- +goose Down
DROP TABLE IF EXISTS of_request_security_events;
ALTER TABLE of_node_access_logs
    DROP CONSTRAINT IF EXISTS valid_detection_count,
    DROP COLUMN IF EXISTS detections_truncated,
    DROP COLUMN IF EXISTS detection_count;
