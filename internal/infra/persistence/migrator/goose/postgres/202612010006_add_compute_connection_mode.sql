-- +goose Up
ALTER TABLE of_nodes ADD COLUMN compute_connection_mode VARCHAR(16) NOT NULL DEFAULT ''
    CHECK (compute_connection_mode IN ('', 'local_unix', 'direct', 'relay'));
ALTER TABLE of_nodes ADD COLUMN compute_relay_pool_id BIGINT NOT NULL DEFAULT 0
    CHECK ((compute_connection_mode = 'relay' AND compute_relay_pool_id > 0)
        OR (compute_connection_mode <> 'relay' AND compute_relay_pool_id = 0));
CREATE INDEX idx_of_nodes_compute_relay_pool ON of_nodes (compute_relay_pool_id);
ALTER TABLE of_tunnel_relays DROP COLUMN compute_gateway_url;

-- +goose Down
ALTER TABLE of_tunnel_relays ADD COLUMN compute_gateway_url VARCHAR(512) NOT NULL DEFAULT '';
DROP INDEX idx_of_nodes_compute_relay_pool;
ALTER TABLE of_nodes DROP COLUMN compute_relay_pool_id;
ALTER TABLE of_nodes DROP COLUMN compute_connection_mode;
