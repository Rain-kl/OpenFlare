-- +goose Up
ALTER TABLE of_tunnel_services ADD COLUMN edge_node_id INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_of_tunnel_services_edge_node ON of_tunnel_services (edge_node_id);

-- +goose Down
DROP INDEX idx_of_tunnel_services_edge_node;
ALTER TABLE of_tunnel_services DROP COLUMN edge_node_id;
