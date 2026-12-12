-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN site_route_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_node_access_logs ADD COLUMN site_release_sequence INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_node_access_logs ADD COLUMN site_payload_checksum TEXT NOT NULL DEFAULT ''
    CONSTRAINT valid_site_scope CHECK (
        (site_route_id = 0 AND site_release_sequence = 0 AND site_payload_checksum = '')
        OR (request_id <> '' AND typeof(site_route_id) = 'integer' AND site_route_id > 0
            AND typeof(site_release_sequence) = 'integer' AND site_release_sequence > 0
            AND typeof(site_payload_checksum) = 'text' AND length(site_payload_checksum) = 64
            AND length(CAST(site_payload_checksum AS BLOB)) = 64 AND site_payload_checksum NOT GLOB '*[^0-9a-f]*')
    );

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN site_payload_checksum;
ALTER TABLE of_node_access_logs DROP COLUMN site_release_sequence;
ALTER TABLE of_node_access_logs DROP COLUMN site_route_id;
