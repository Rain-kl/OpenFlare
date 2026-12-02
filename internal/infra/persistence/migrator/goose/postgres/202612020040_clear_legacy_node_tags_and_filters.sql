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
SET value = (value::jsonb - 'fill_groups' - 'backbone_links' - 'http_groups')::text,
    updated_at = CURRENT_TIMESTAMP
WHERE key = 'ofc_policy'
  AND value ~ '^\s*\{'
  AND (
      value::jsonb ? 'fill_groups'
      OR value::jsonb ? 'backbone_links'
      OR value::jsonb ? 'http_groups'
  );

-- Strip retired filters.network_groups from preset config_json while preserving remaining settings.
UPDATE of_dns_policies
SET config_json = (config_json::jsonb #- '{filters,network_groups}')::text,
    revision = revision + 1,
    updated_at = CURRENT_TIMESTAMP
WHERE config_json ~ '^\s*\{'
  AND (config_json::jsonb -> 'filters') ? 'network_groups';

-- Strip retired filters.network_groups from visual flow graph nodes inside config_json.
UPDATE of_dns_policies
SET config_json = jsonb_set(
        config_json::jsonb,
        '{graph,nodes}',
        COALESCE((
            SELECT jsonb_agg(
                CASE
                    WHEN jsonb_typeof(node -> 'data' -> 'filters') = 'object'
                         AND (node -> 'data' -> 'filters') ? 'network_groups'
                    THEN jsonb_set(node, '{data,filters}', (node -> 'data' -> 'filters') - 'network_groups')
                    ELSE node
                END
            )
            FROM jsonb_array_elements(config_json::jsonb -> 'graph' -> 'nodes') AS node
        ), '[]'::jsonb)
    )::text,
    revision = revision + 1,
    updated_at = CURRENT_TIMESTAMP
WHERE config_json ~ '^\s*\{'
  AND jsonb_typeof(config_json::jsonb -> 'graph' -> 'nodes') = 'array'
  AND config_json LIKE '%network_groups%';

-- Strip retired filters.network_groups expressions from compiled JDM documents while preserving other rules.
UPDATE of_dns_policies
SET jdm_json = jsonb_set(
        jdm_json::jsonb,
        '{nodes}',
        COALESCE((
            SELECT jsonb_agg(
                CASE
                    WHEN jsonb_typeof(node -> 'content' -> 'expressions') = 'array'
                    THEN jsonb_set(
                        node,
                        '{content,expressions}',
                        COALESCE((
                            SELECT jsonb_agg(expr)
                            FROM jsonb_array_elements(node -> 'content' -> 'expressions') AS expr
                            WHERE expr ->> 'key' <> 'filters.network_groups'
                        ), '[]'::jsonb)
                    )
                    ELSE node
                END
            )
            FROM jsonb_array_elements(jdm_json::jsonb -> 'nodes') AS node
        ), '[]'::jsonb)
    )::text,
    revision = revision + 1,
    updated_at = CURRENT_TIMESTAMP
WHERE jdm_json ~ '^\s*\{'
  AND jsonb_typeof(jdm_json::jsonb -> 'nodes') = 'array'
  AND jdm_json LIKE '%filters.network_groups%';

-- +goose Down
SELECT 1;
