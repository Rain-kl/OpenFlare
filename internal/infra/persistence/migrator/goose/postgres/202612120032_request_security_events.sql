-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN detection_count SMALLINT NOT NULL DEFAULT 0 CHECK (detection_count BETWEEN 0 AND 32 AND (detection_count = 0 OR request_id <> ''));
ALTER TABLE of_node_access_logs ADD COLUMN detections_truncated SMALLINT NOT NULL DEFAULT 0 CHECK (detections_truncated IN (0,1) AND (detections_truncated = 0 OR request_id <> ''));

CREATE TABLE of_request_security_events (
    event_id TEXT NOT NULL CHECK (event_id ~ '^[0-9a-f]{32}$' AND event_id <> '00000000000000000000000000000000'),
    access_log_id BIGINT NOT NULL CHECK (access_log_id > 0),
    request_id TEXT NOT NULL CHECK (request_id ~ '^[0-9a-f]{32}$' AND request_id <> '00000000000000000000000000000000' AND request_id <> event_id),
    node_id TEXT NOT NULL CHECK (octet_length(node_id) BETWEEN 1 AND 64),
    logged_at TIMESTAMPTZ NOT NULL,
    ordinal SMALLINT NOT NULL CHECK (ordinal BETWEEN 1 AND 32),
    flow_id BIGINT NOT NULL CHECK (flow_id >= 0),
    flow_node_id TEXT NOT NULL CHECK (octet_length(flow_node_id) <= 128),
    reason TEXT NOT NULL CHECK (octet_length(reason) <= 48),
    attack_group_id BIGINT CHECK (attack_group_id IS NULL OR (attack_group_id >= 0)),
    rule_id BIGINT CHECK (rule_id IS NULL OR (rule_id BETWEEN 0 AND 4294967295)),
    rule_level TEXT NOT NULL CHECK (octet_length(rule_level) <= 16),
    PRIMARY KEY (event_id, logged_at),
    UNIQUE (access_log_id, ordinal, logged_at)
) PARTITION BY RANGE (logged_at);
CREATE INDEX idx_request_events_retention ON of_request_security_events (logged_at);
CREATE INDEX idx_request_events_node_retention ON of_request_security_events (node_id, logged_at);

-- +goose StatementBegin
DO $$
DECLARE
    d date;
    utc_month date := date_trunc('month', now() AT TIME ZONE 'UTC')::date;
BEGIN
    FOR d IN SELECT generate_series(utc_month - interval '1 month', utc_month + interval '2 months', interval '1 month')::date
    LOOP
        EXECUTE format('CREATE TABLE IF NOT EXISTS of_request_security_events_%s PARTITION OF of_request_security_events FOR VALUES FROM (%L) TO (%L)',
            to_char(d, 'YYYYMM'), d::timestamp AT TIME ZONE 'UTC', (d + interval '1 month') AT TIME ZONE 'UTC');
    END LOOP;
END $$;
-- +goose StatementEnd
-- +goose Down
DROP TABLE of_request_security_events;
ALTER TABLE of_node_access_logs DROP COLUMN detections_truncated;
ALTER TABLE of_node_access_logs DROP COLUMN detection_count;
