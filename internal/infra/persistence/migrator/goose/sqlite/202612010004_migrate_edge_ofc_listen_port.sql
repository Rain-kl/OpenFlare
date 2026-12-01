-- +goose Up
WITH legacy AS (
    SELECT n.id, json_extract(COALESCE(a.settings_json, d.settings_json, '{}'), '$.ofc_peer_port') AS port
    FROM of_nodes n
    LEFT JOIN of_performance_policies a ON a.id = n.performance_policy_id
    LEFT JOIN of_performance_policies d ON d.preset_key = 'default'
    WHERE n.node_type = 'edge_node'
)
UPDATE of_nodes SET ofc_peer_listen_port = legacy.port
FROM legacy WHERE of_nodes.id = legacy.id AND typeof(legacy.port) = 'integer' AND legacy.port BETWEEN 1 AND 65535;

-- +goose Down
SELECT 1;
