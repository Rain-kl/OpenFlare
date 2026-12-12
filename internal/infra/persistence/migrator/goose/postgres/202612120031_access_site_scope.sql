-- +goose Up
ALTER TABLE of_node_access_logs
    ADD COLUMN site_route_id BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN site_release_sequence BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN site_payload_checksum TEXT NOT NULL DEFAULT '',
    ADD CONSTRAINT valid_site_scope CHECK (
        (site_route_id = 0 AND site_release_sequence = 0 AND site_payload_checksum = '')
        OR (request_id <> '' AND site_route_id > 0 AND site_release_sequence > 0 AND site_payload_checksum ~ '^[0-9a-f]{64}$')
    );

-- +goose Down
ALTER TABLE of_node_access_logs DROP CONSTRAINT valid_site_scope,
    DROP COLUMN site_payload_checksum, DROP COLUMN site_release_sequence, DROP COLUMN site_route_id;
