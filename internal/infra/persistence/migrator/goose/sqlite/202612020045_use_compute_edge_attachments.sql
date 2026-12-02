-- +goose Up
DROP INDEX idx_of_compute_relay_node_relay;
DROP INDEX idx_of_compute_relay_relay;
DROP INDEX idx_of_compute_relay_service;
ALTER TABLE of_compute_relay_attachments RENAME TO of_compute_edge_attachments;
ALTER TABLE of_compute_edge_attachments RENAME COLUMN relay_id TO edge_node_id;
CREATE UNIQUE INDEX idx_of_compute_edge_node_edge ON of_compute_edge_attachments (compute_node_id, edge_node_id);
CREATE INDEX idx_of_compute_edge_lease ON of_compute_edge_attachments (edge_node_id, lease_expires_at);
CREATE UNIQUE INDEX idx_of_compute_edge_service ON of_compute_edge_attachments (edge_node_id, service_name);
DROP INDEX idx_of_nodes_compute_relay_pool;
ALTER TABLE of_nodes DROP COLUMN compute_relay_pool_id;
ALTER TABLE of_nodes DROP COLUMN compute_connection_mode;

-- +goose Down
ALTER TABLE of_nodes ADD COLUMN compute_connection_mode VARCHAR(16) NOT NULL DEFAULT ''
    CHECK (compute_connection_mode IN ('', 'local_unix', 'direct', 'relay'));
ALTER TABLE of_nodes ADD COLUMN compute_relay_pool_id INTEGER NOT NULL DEFAULT 0
    CHECK ((compute_connection_mode = 'relay' AND compute_relay_pool_id > 0)
        OR (compute_connection_mode <> 'relay' AND compute_relay_pool_id = 0));
CREATE INDEX idx_of_nodes_compute_relay_pool ON of_nodes (compute_relay_pool_id);
DROP INDEX idx_of_compute_edge_node_edge;
DROP INDEX idx_of_compute_edge_lease;
DROP INDEX idx_of_compute_edge_service;
ALTER TABLE of_compute_edge_attachments RENAME COLUMN edge_node_id TO relay_id;
ALTER TABLE of_compute_edge_attachments RENAME TO of_compute_relay_attachments;
CREATE UNIQUE INDEX idx_of_compute_relay_node_relay ON of_compute_relay_attachments (compute_node_id, relay_id);
CREATE INDEX idx_of_compute_relay_relay ON of_compute_relay_attachments (relay_id, lease_expires_at);
CREATE UNIQUE INDEX idx_of_compute_relay_service ON of_compute_relay_attachments (relay_id, service_name);
