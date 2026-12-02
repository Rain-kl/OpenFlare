-- +goose Up
DROP INDEX idx_of_tunnels_pool_id;
DROP INDEX idx_of_tunnel_attachments_connector_target;
DROP INDEX idx_of_tunnel_attachments_relay_id;
DROP INDEX idx_of_tunnel_services_relay_id;
ALTER TABLE of_tunnels DROP COLUMN pool_id;
ALTER TABLE of_tunnels DROP COLUMN preferred_transport;
ALTER TABLE of_tunnels DROP COLUMN fallback_transports_json;
ALTER TABLE of_tunnel_attachments DROP COLUMN relay_id;
ALTER TABLE of_tunnel_services DROP COLUMN relay_id;
CREATE UNIQUE INDEX idx_of_tunnel_attachments_connector_target ON of_tunnel_attachments (connector_id, edge_node_id);
DROP TABLE of_tunnel_relays;
DROP TABLE of_tunnel_relay_pools;

-- +goose Down
-- Old relay credentials and port assignments can only be restored from a backup.
SELECT irreversible_standalone_relay_retirement_restore_from_backup();
