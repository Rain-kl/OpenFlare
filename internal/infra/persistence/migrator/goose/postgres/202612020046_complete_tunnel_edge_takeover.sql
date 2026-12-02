-- +goose Up
WITH single_owner AS (
    SELECT MIN(id) AS id FROM w_users
    WHERE is_active = TRUE AND is_admin = TRUE AND username <> 'system'
    HAVING COUNT(*) = 1
)
UPDATE of_tunnels
SET owner_user_id = (SELECT id FROM single_owner)
WHERE owner_user_id = 0 AND EXISTS (SELECT 1 FROM single_owner);

-- Remove pinned and pool-selected legacy listeners. Explicit Edge bindings survive.
DELETE FROM of_tunnel_services
WHERE edge_node_id = 0 AND (relay_id <> 0 OR tunnel_id IN (
    SELECT id FROM of_tunnels WHERE region_id IS NULL
));

-- A listener or verified connector can only be configured after the controller starts.
UPDATE of_tunnels SET region_id = 0, config_revision = config_revision + 1
WHERE region_id IS NULL AND owner_user_id <> 0;
DELETE FROM of_tunnel_attachments WHERE edge_node_id = 0;
UPDATE of_tunnel_connectors SET connected_relays_json = '[]' WHERE connected_relays_json <> '[]';
DELETE FROM w_system_configs WHERE key = 'relay_discovery_token';
UPDATE w_system_configs SET description = CASE key
    WHEN 'tunnel_update_repo' THEN 'openflared GitHub Release 更新仓库'
    WHEN 'tunnel_heartbeat_interval' THEN '隧道连接器心跳周期（毫秒）'
    WHEN 'tunnel_lease_ttl_seconds' THEN 'Edge 附着租约有效时间（秒）'
    WHEN 'tunnel_default_ha_relays' THEN '每个连接器默认维护的稳定 Edge 连接数'
    END
WHERE key IN ('tunnel_update_repo', 'tunnel_heartbeat_interval', 'tunnel_lease_ttl_seconds', 'tunnel_default_ha_relays');

-- +goose Down
SELECT 1;
