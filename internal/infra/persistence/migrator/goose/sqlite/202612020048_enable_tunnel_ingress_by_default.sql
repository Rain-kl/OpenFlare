-- +goose Up
-- Enable the standard ingress on Edge nodes without an overlapping TCP service.
UPDATE of_nodes
SET tunnel_ingress_port = 19944
WHERE node_type = 'edge_node' AND engine = 'pingora' AND tunnel_ingress_port = 0
  AND NOT EXISTS (
      SELECT 1
      FROM of_tunnel_services AS s
      JOIN of_tunnels AS t ON t.id = s.tunnel_id AND t.owner_user_id = of_nodes.owner_user_id
      WHERE s.enabled AND s.service_type = 'tcp' AND s.listen_port = 19944
        AND (
            s.edge_node_id = of_nodes.id
            OR (
                s.edge_node_id = 0 AND t.region_id IS NOT NULL AND (
                    t.region_id = 0
                    OR EXISTS (
                        SELECT 1
                        FROM of_node_tag_bindings AS b
                        JOIN of_node_tags AS g ON g.id = b.tag_id
                        WHERE b.node_id = of_nodes.node_id AND g.id = t.region_id
                          AND g.owner_user_id = of_nodes.owner_user_id AND g.kind = 'region'
                    )
                )
            )
        )
  );

-- +goose Down
-- Keep the configured ports because administrators can change them after upgrade.
SELECT 1;
