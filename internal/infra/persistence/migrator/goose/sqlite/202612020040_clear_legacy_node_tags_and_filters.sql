-- +goose Up
-- Remove bindings to legacy unowned ordinary node tags and any orphaned bindings,
-- while preserving owner-scoped tags, region tags, bindings, and resource references.
DELETE FROM of_node_tag_bindings
WHERE tag_id IN (
    SELECT id FROM of_node_tags WHERE owner_user_id = 0 AND kind = 'ordinary'
)
   OR tag_id NOT IN (SELECT id FROM of_node_tags);

DELETE FROM of_node_tags
WHERE owner_user_id = 0 AND kind = 'ordinary';

-- Strip retired per-group OFC fill/backbone/http fields while preserving adaptive_topology.
UPDATE w_system_configs
SET value = json_remove(value, '$.fill_groups', '$.backbone_links', '$.http_groups'),
    updated_at = CURRENT_TIMESTAMP
WHERE key = 'ofc_policy'
  AND json_valid(value) = 1
  AND json_type(value) = 'object'
  AND (
      json_type(value, '$.fill_groups') IS NOT NULL
      OR json_type(value, '$.backbone_links') IS NOT NULL
      OR json_type(value, '$.http_groups') IS NOT NULL
  );

-- Strip retired filters.network_groups from preset config_json while preserving remaining settings.
UPDATE of_dns_policies
SET config_json = json_remove(config_json, '$.filters.network_groups'),
    revision = revision + 1,
    updated_at = CURRENT_TIMESTAMP
WHERE json_valid(config_json) = 1
  AND json_type(config_json, '$.filters.network_groups') IS NOT NULL;

-- Strip retired filters.network_groups from visual flow graph nodes inside config_json.
UPDATE of_dns_policies
SET config_json = json_set(
        config_json,
        '$.graph.nodes',
        json((
            SELECT COALESCE(json_group_array(
                CASE
                    WHEN json_type(node.value, '$.data.filters.network_groups') IS NOT NULL
                    THEN json_remove(node.value, '$.data.filters.network_groups')
                    ELSE json(node.value)
                END
            ), '[]')
            FROM json_each(json_extract(of_dns_policies.config_json, '$.graph.nodes')) AS node
        ))
    ),
    revision = revision + 1,
    updated_at = CURRENT_TIMESTAMP
WHERE json_valid(config_json) = 1
  AND json_type(config_json, '$.graph.nodes') = 'array'
  AND config_json LIKE '%network_groups%';

-- Strip retired filters.network_groups expressions from compiled JDM documents while preserving other rules.
UPDATE of_dns_policies
SET jdm_json = json_set(
        jdm_json,
        '$.nodes',
        json((
            SELECT COALESCE(json_group_array(
                CASE
                    WHEN json_type(node.value, '$.content.expressions') = 'array'
                    THEN json_set(
                        node.value,
                        '$.content.expressions',
                        json((
                            SELECT COALESCE(json_group_array(json(expr.value)), '[]')
                            FROM json_each(json_extract(node.value, '$.content.expressions')) AS expr
                            WHERE COALESCE(json_extract(expr.value, '$.key'), '') <> 'filters.network_groups'
                        ))
                    )
                    ELSE json(node.value)
                END
            ), '[]')
            FROM json_each(json_extract(of_dns_policies.jdm_json, '$.nodes')) AS node
        ))
    ),
    revision = revision + 1,
    updated_at = CURRENT_TIMESTAMP
WHERE json_valid(jdm_json) = 1
  AND json_type(jdm_json, '$.nodes') = 'array'
  AND jdm_json LIKE '%filters.network_groups%';

-- +goose Down
SELECT 1;
