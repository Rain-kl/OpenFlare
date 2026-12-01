-- +goose Up
WITH legacy AS (
    SELECT n.id, COALESCE(a.settings_json, d.settings_json)::jsonb ->> 'ofc_peer_port' AS port
    FROM of_nodes n
    LEFT JOIN of_performance_policies a ON a.id = n.performance_policy_id
    LEFT JOIN of_performance_policies d ON d.preset_key = 'default'
    WHERE n.node_type = 'edge_node'
), valid AS (
    SELECT id, CASE WHEN port ~ '^[0-9]{1,5}$' THEN port::integer END AS port
    FROM legacy
)
UPDATE of_nodes n SET ofc_peer_listen_port = valid.port
FROM valid WHERE n.id = valid.id AND valid.port BETWEEN 1 AND 65535;

-- +goose Down
SELECT 1;
