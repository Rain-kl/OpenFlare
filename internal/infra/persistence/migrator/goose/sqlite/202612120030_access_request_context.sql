-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN request_id TEXT NOT NULL DEFAULT ''
    CHECK (request_id = '' OR (length(request_id) = 32 AND length(CAST(request_id AS BLOB)) = 32 AND request_id NOT GLOB '*[^0-9a-f]*' AND request_id <> '00000000000000000000000000000000'));
ALTER TABLE of_node_access_logs ADD COLUMN started_at_unix_us INTEGER NOT NULL DEFAULT 0
    CHECK (typeof(started_at_unix_us) = 'integer' AND started_at_unix_us BETWEEN 0 AND 9223372036854775);
ALTER TABLE of_node_access_logs ADD COLUMN peer_addr TEXT NOT NULL DEFAULT '' CHECK (length(CAST(peer_addr AS BLOB)) <= 45);
ALTER TABLE of_node_access_logs ADD COLUMN client_ip_source TEXT NOT NULL DEFAULT ''
    CHECK ((client_ip_source = '' AND peer_addr = '') OR (client_ip_source IN ('peer','trusted_proxy') AND peer_addr <> ''));
CREATE INDEX idx_node_access_request_id ON of_node_access_logs (request_id) WHERE request_id <> '';

-- +goose Down
DROP INDEX idx_node_access_request_id;
ALTER TABLE of_node_access_logs DROP COLUMN client_ip_source;
ALTER TABLE of_node_access_logs DROP COLUMN peer_addr;
ALTER TABLE of_node_access_logs DROP COLUMN started_at_unix_us;
ALTER TABLE of_node_access_logs DROP COLUMN request_id;
