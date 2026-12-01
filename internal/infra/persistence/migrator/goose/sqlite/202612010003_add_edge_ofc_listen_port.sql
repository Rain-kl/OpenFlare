-- +goose Up
ALTER TABLE of_nodes ADD COLUMN ofc_peer_listen_port INTEGER NOT NULL DEFAULT 19943 CHECK (ofc_peer_listen_port BETWEEN 1 AND 65535);
DROP INDEX IF EXISTS idx_of_nodes_ofc_group;
CREATE INDEX idx_of_nodes_ofc_group ON of_nodes (network_group, node_id)
    WHERE ofc_peer_port > 0 AND node_type = 'edge_node' AND quarantined_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_of_nodes_ofc_group;
CREATE INDEX idx_of_nodes_ofc_group ON of_nodes (network_group, node_id)
    WHERE ofc_peer_port > 0 AND node_type = 'edge_node' AND ip_manual_override = TRUE AND quarantined_at IS NULL;
ALTER TABLE of_nodes DROP COLUMN ofc_peer_listen_port;
