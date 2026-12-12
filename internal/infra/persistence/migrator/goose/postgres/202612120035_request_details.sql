-- +goose Up
CREATE TABLE of_request_details (
    access_log_id BIGINT NOT NULL CHECK (access_log_id > 0),
    logged_at TIMESTAMPTZ NOT NULL,
    request_id TEXT NOT NULL CHECK (request_id ~ '^[0-9a-f]{32}$' AND request_id <> '00000000000000000000000000000000'),
    node_id TEXT NOT NULL CHECK (octet_length(node_id) BETWEEN 1 AND 64),
    site_route_id BIGINT NOT NULL CHECK (site_route_id > 0),
    site_release_sequence BIGINT NOT NULL CHECK (site_release_sequence > 0),
    site_payload_checksum TEXT NOT NULL CHECK (site_payload_checksum ~ '^[0-9a-f]{64}$'),
    expires_at_unix_us BIGINT NOT NULL CHECK (expires_at_unix_us > 0),
    detail_json TEXT NOT NULL CHECK (octet_length(detail_json) BETWEEN 1 AND 24576),
    PRIMARY KEY (access_log_id, logged_at)
) PARTITION BY RANGE (logged_at);
CREATE INDEX idx_request_details_expiry ON of_request_details (expires_at_unix_us);
CREATE INDEX idx_request_details_retention ON of_request_details (logged_at);
CREATE INDEX idx_request_details_node_retention ON of_request_details (node_id, logged_at);

-- +goose StatementBegin
DO $$
DECLARE
    d date;
    utc_month date := date_trunc('month', now() AT TIME ZONE 'UTC')::date;
BEGIN
    FOR d IN SELECT generate_series(utc_month - interval '1 month', utc_month + interval '2 months', interval '1 month')::date
    LOOP
        EXECUTE format('CREATE TABLE IF NOT EXISTS of_request_details_%s PARTITION OF of_request_details FOR VALUES FROM (%L) TO (%L)',
            to_char(d, 'YYYYMM'), d::timestamp AT TIME ZONE 'UTC', (d + interval '1 month') AT TIME ZONE 'UTC');
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE of_request_details;
