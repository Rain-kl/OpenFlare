-- +goose Up
UPDATE of_edge_snapshot_state
SET source_revision = source_revision + 1
WHERE id = 1
  AND EXISTS (SELECT 1 FROM of_config_versions WHERE engine = 'openresty' OR source_version <> '');

DELETE FROM w_system_configs
WHERE key LIKE 'openresty_%' OR key = 'pingora_enabled';

DELETE FROM of_config_versions
WHERE engine = 'openresty';

-- +goose Down
SELECT 1;
