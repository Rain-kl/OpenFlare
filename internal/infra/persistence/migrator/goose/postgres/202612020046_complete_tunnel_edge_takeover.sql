-- +goose Up
WITH single_owner AS (
    SELECT MIN(id) AS id FROM w_users
    WHERE is_active = TRUE AND is_admin = TRUE AND username <> 'system'
    HAVING COUNT(*) = 1
)
UPDATE of_tunnels
SET owner_user_id = (SELECT id FROM single_owner)
WHERE owner_user_id = 0 AND EXISTS (SELECT 1 FROM single_owner);

-- +goose StatementBegin
DO $$
DECLARE
    blocked_id BIGINT;
BEGIN
    SELECT id INTO blocked_id FROM (
        SELECT s.id
FROM of_tunnel_services AS s
JOIN of_tunnels AS t ON t.id = s.tunnel_id
WHERE s.enabled AND (s.relay_id <> 0 OR t.region_id IS NULL)
    ) AS pending ORDER BY id LIMIT 1;
    IF blocked_id IS NOT NULL THEN
        RAISE EXCEPTION 'Tunnel service % still needs Edge port takeover; complete or disable it before retiring Relay', blocked_id;
    END IF;
    SELECT id INTO blocked_id FROM (
        SELECT t.id FROM of_tunnels AS t
WHERE t.owner_user_id = 0 OR (
    t.enabled AND t.quarantined_at IS NULL AND (
        (t.region_id IS NULL AND EXISTS (
            SELECT 1 FROM of_proxy_routes AS r
            WHERE r.tunnel_id = t.id AND r.enabled AND r.upstream_type = 'tunnel'
        )) OR (
            EXISTS (SELECT 1 FROM of_tunnel_attachments AS a
                WHERE a.tunnel_id = t.id AND a.edge_node_id = 0 AND a.state IN ('active', 'draining')
                  AND a.lease_expires_at > CURRENT_TIMESTAMP)
            AND NOT EXISTS (SELECT 1 FROM of_tunnel_attachments AS a
                JOIN of_nodes AS n ON n.id = a.edge_node_id AND n.owner_user_id = t.owner_user_id
                WHERE a.tunnel_id = t.id AND t.region_id IS NOT NULL AND a.state = 'active'
                  AND a.relay_verified_at IS NOT NULL AND a.lease_expires_at > CURRENT_TIMESTAMP)
        )
    )
)
    ) AS pending ORDER BY id LIMIT 1;
    IF blocked_id IS NOT NULL THEN
        RAISE EXCEPTION 'Tunnel % still needs an owner, region or verified Edge attachment before retiring Relay', blocked_id;
    END IF;
END $$;
-- +goose StatementEnd

UPDATE of_tunnels SET region_id = 0 WHERE region_id IS NULL;
DELETE FROM of_tunnel_attachments WHERE edge_node_id = 0;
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
