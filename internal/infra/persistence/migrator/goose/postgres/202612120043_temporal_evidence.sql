-- +goose Up
CREATE TABLE of_temporal_evidence (
    evidence_id TEXT NOT NULL CHECK (length(evidence_id) = 64),
    logged_at TIMESTAMPTZ NOT NULL,
    started_at_unix_us BIGINT NOT NULL CHECK (started_at_unix_us > 0),
    available_at_unix_us BIGINT NOT NULL CHECK (available_at_unix_us >= started_at_unix_us),
    site_route_id BIGINT NOT NULL CHECK (site_route_id > 0),
    host TEXT NOT NULL CHECK (length(host) BETWEEN 1 AND 253),
    remote_addr TEXT NOT NULL CHECK (length(remote_addr) BETWEEN 1 AND 45),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    scenario TEXT NOT NULL CHECK (length(scenario) BETWEEN 1 AND 128),
    scenario_version TEXT NOT NULL CHECK (length(scenario_version) BETWEEN 1 AND 64),
    event_count INTEGER NOT NULL CHECK (event_count > 1),
    request_ids TEXT NOT NULL CHECK (length(request_ids) BETWEEN 65 AND 527),
    PRIMARY KEY (logged_at, evidence_id)
) PARTITION BY RANGE (logged_at);
CREATE INDEX idx_temporal_ip_time ON of_temporal_evidence (remote_addr, logged_at, evidence_id);
CREATE INDEX idx_temporal_node_time ON of_temporal_evidence (node_id, logged_at);

-- +goose StatementBegin
DO $$
DECLARE
    d date;
    utc_month date := date_trunc('month', now() AT TIME ZONE 'UTC')::date;
BEGIN
    FOR d IN SELECT generate_series(utc_month - interval '1 month', utc_month + interval '2 months', interval '1 month')::date
    LOOP
        EXECUTE format('CREATE TABLE IF NOT EXISTS of_temporal_evidence_%s PARTITION OF of_temporal_evidence FOR VALUES FROM (%L) TO (%L)',
            to_char(d, 'YYYYMM'), d::timestamp AT TIME ZONE 'UTC', (d + interval '1 month') AT TIME ZONE 'UTC');
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE of_temporal_evidence;
