-- +goose Up
ALTER TABLE of_nodes ADD COLUMN tunnel_ingress_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_nodes ADD COLUMN tunnel_ingress_live_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_tunnels ADD COLUMN owner_user_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_tunnels ADD COLUMN region_id INTEGER;
ALTER TABLE of_tunnel_attachments ADD COLUMN edge_node_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_tunnel_attachments ADD COLUMN primary_link BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX idx_of_tunnel_attachments_edge ON of_tunnel_attachments (edge_node_id);
DROP INDEX idx_of_tunnel_attachments_conn_relay;
CREATE UNIQUE INDEX idx_of_tunnel_attachments_connector_target ON of_tunnel_attachments (connector_id, relay_id, edge_node_id);

-- +goose Down
DELETE FROM of_tunnel_attachments WHERE edge_node_id <> 0;
DROP INDEX idx_of_tunnel_attachments_connector_target;
CREATE UNIQUE INDEX idx_of_tunnel_attachments_conn_relay ON of_tunnel_attachments (connector_id, relay_id);
DROP INDEX idx_of_tunnel_attachments_edge;
ALTER TABLE of_tunnel_attachments DROP COLUMN primary_link;
ALTER TABLE of_tunnel_attachments DROP COLUMN edge_node_id;
ALTER TABLE of_tunnels DROP COLUMN region_id;
ALTER TABLE of_tunnels DROP COLUMN owner_user_id;
ALTER TABLE of_nodes DROP COLUMN tunnel_ingress_live_port;
ALTER TABLE of_nodes DROP COLUMN tunnel_ingress_port;
