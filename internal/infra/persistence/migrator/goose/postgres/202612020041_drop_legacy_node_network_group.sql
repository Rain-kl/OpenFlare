-- +goose Up
DROP INDEX IF EXISTS idx_of_nodes_ofc_group;
CREATE INDEX IF NOT EXISTS idx_of_nodes_ofc_owner ON of_nodes (owner_user_id, node_id)
    WHERE ofc_peer_port > 0 AND node_type = 'edge_node' AND quarantined_at IS NULL;
ALTER TABLE of_nodes DROP COLUMN IF EXISTS network_group;

-- +goose Down
ALTER TABLE of_nodes ADD COLUMN IF NOT EXISTS network_group VARCHAR(64) NOT NULL DEFAULT '';
DROP INDEX IF EXISTS idx_of_nodes_ofc_owner;
CREATE INDEX IF NOT EXISTS idx_of_nodes_ofc_group ON of_nodes (network_group, node_id)
    WHERE ofc_peer_port > 0 AND node_type = 'edge_node' AND quarantined_at IS NULL;
