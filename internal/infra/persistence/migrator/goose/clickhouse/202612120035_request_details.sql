-- +goose Up
CREATE TABLE IF NOT EXISTS of_request_details (
    access_log_id UInt64,
    logged_at DateTime64(6, 'UTC'),
    request_id String,
    node_id String,
    site_route_id UInt64,
    site_release_sequence Int64,
    site_payload_checksum String,
    expires_at_unix_us Int64,
    detail_json String,
    CONSTRAINT detail_request CHECK access_log_id BETWEEN 1 AND 9223372036854775807
        AND match(request_id,'^[0-9a-f]{32}$') AND request_id != '00000000000000000000000000000000'
        AND length(node_id) BETWEEN 1 AND 64,
    CONSTRAINT detail_site CHECK site_route_id BETWEEN 1 AND 9223372036854775807
        AND site_release_sequence > 0 AND match(site_payload_checksum,'^[0-9a-f]{64}$'),
    CONSTRAINT detail_bounded CHECK expires_at_unix_us > 0 AND length(detail_json) BETWEEN 1 AND 24576,
    INDEX idx_request_details_expiry expires_at_unix_us TYPE minmax GRANULARITY 1
) ENGINE = MergeTree PARTITION BY toYYYYMM(logged_at) ORDER BY (access_log_id, logged_at);

-- +goose Down
DROP TABLE IF EXISTS of_request_details;
