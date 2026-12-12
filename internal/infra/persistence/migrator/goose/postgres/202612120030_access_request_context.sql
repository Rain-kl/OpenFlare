-- +goose Up
ALTER TABLE of_node_access_logs
    ADD COLUMN request_id TEXT NOT NULL DEFAULT '' CHECK (request_id = '' OR (request_id ~ '^[0-9a-f]{32}$' AND request_id <> '00000000000000000000000000000000')),
    ADD COLUMN started_at_unix_us BIGINT NOT NULL DEFAULT 0 CHECK (started_at_unix_us BETWEEN 0 AND 9223372036854775),
    ADD COLUMN peer_addr TEXT NOT NULL DEFAULT '' CHECK (octet_length(peer_addr) <= 45),
    ADD COLUMN client_ip_source TEXT NOT NULL DEFAULT '' CHECK ((client_ip_source = '' AND peer_addr = '') OR (client_ip_source IN ('peer','trusted_proxy') AND peer_addr <> ''));
CREATE INDEX idx_node_access_request_id ON of_node_access_logs (request_id) WHERE request_id <> '';

-- +goose Down
DROP INDEX idx_node_access_request_id;
ALTER TABLE of_node_access_logs DROP COLUMN client_ip_source, DROP COLUMN peer_addr, DROP COLUMN started_at_unix_us, DROP COLUMN request_id;
