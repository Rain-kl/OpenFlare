-- +goose Up
ALTER TABLE of_node_access_logs
    ADD COLUMN IF NOT EXISTS site_route_id UInt64 DEFAULT 0,
    ADD COLUMN IF NOT EXISTS site_release_sequence Int64 DEFAULT 0,
    ADD COLUMN IF NOT EXISTS site_payload_checksum String DEFAULT '',
    ADD CONSTRAINT IF NOT EXISTS valid_site_scope CHECK (
        (site_route_id = 0 AND site_release_sequence = 0 AND site_payload_checksum = '')
        OR (request_id != '' AND site_route_id BETWEEN 1 AND 9223372036854775807
            AND site_release_sequence > 0 AND match(site_payload_checksum, '^[0-9a-f]{64}$'))
    );

-- +goose Down
ALTER TABLE of_node_access_logs
    DROP CONSTRAINT IF EXISTS valid_site_scope,
    DROP COLUMN IF EXISTS site_payload_checksum,
    DROP COLUMN IF EXISTS site_release_sequence,
    DROP COLUMN IF EXISTS site_route_id;
