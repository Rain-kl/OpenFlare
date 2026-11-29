-- +goose Up
ALTER TABLE of_nodes ADD COLUMN ofc_peer_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_nodes ADD COLUMN ofc_peer_certificate VARCHAR(1024) NOT NULL DEFAULT '';
CREATE INDEX idx_of_nodes_ofc_group ON of_nodes (network_group, node_id)
    WHERE ofc_peer_port > 0 AND node_type = 'edge_node' AND ip_manual_override = TRUE AND quarantined_at IS NULL;

-- +goose Down
DROP INDEX idx_of_nodes_ofc_group;
ALTER TABLE of_nodes DROP COLUMN ofc_peer_certificate;
ALTER TABLE of_nodes DROP COLUMN ofc_peer_port;
