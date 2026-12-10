-- +goose Up
ALTER TABLE of_nodes RENAME COLUMN openresty_status TO edge_status;
ALTER TABLE of_nodes RENAME COLUMN openresty_message TO edge_message;
ALTER TABLE of_nodes RENAME COLUMN openresty_connections TO edge_connections;
ALTER TABLE of_nodes RENAME COLUMN restart_openresty_requested TO restart_edge_requested;
ALTER TABLE of_nodes ALTER COLUMN engine SET DEFAULT 'pingora';
ALTER TABLE of_config_versions ALTER COLUMN engine SET DEFAULT 'pingora';
ALTER TABLE of_apply_logs ALTER COLUMN engine SET DEFAULT 'pingora';
DROP INDEX IF EXISTS idx_of_config_versions_source_version;
ALTER TABLE of_config_versions
    DROP COLUMN IF EXISTS source_version,
    DROP COLUMN IF EXISTS main_config,
    DROP COLUMN IF EXISTS rendered_config;

-- +goose Down
ALTER TABLE of_config_versions
    ADD COLUMN IF NOT EXISTS rendered_config TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS main_config TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS source_version VARCHAR(32) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_of_config_versions_source_version ON of_config_versions (source_version);
ALTER TABLE of_apply_logs ALTER COLUMN engine SET DEFAULT 'openresty';
ALTER TABLE of_config_versions ALTER COLUMN engine SET DEFAULT 'openresty';
ALTER TABLE of_nodes ALTER COLUMN engine SET DEFAULT 'openresty';
ALTER TABLE of_nodes RENAME COLUMN restart_edge_requested TO restart_openresty_requested;
ALTER TABLE of_nodes RENAME COLUMN edge_connections TO openresty_connections;
ALTER TABLE of_nodes RENAME COLUMN edge_message TO openresty_message;
ALTER TABLE of_nodes RENAME COLUMN edge_status TO openresty_status;
