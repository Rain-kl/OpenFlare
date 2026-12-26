-- +goose Up
UPDATE of_nodes SET ipv4_override = TRIM(ip)
WHERE node_type IN ('edge_node', '') AND ip_manual_override AND ip LIKE '%.%' AND ip NOT LIKE '%:%';
UPDATE of_nodes SET ipv6_override = TRIM(ip)
WHERE node_type IN ('edge_node', '') AND ip_manual_override AND ip LIKE '%:%';

-- +goose Down
-- Preserve manual addresses until the columns are removed.
