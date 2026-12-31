-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN IF NOT EXISTS cache_share_scope VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE of_proxy_routes ADD COLUMN IF NOT EXISTS cache_public_paths TEXT NOT NULL DEFAULT '[]';
ALTER TABLE of_proxy_routes ADD COLUMN IF NOT EXISTS cache_exclude_paths TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE of_proxy_routes DROP COLUMN IF EXISTS cache_exclude_paths;
ALTER TABLE of_proxy_routes DROP COLUMN IF EXISTS cache_public_paths;
ALTER TABLE of_proxy_routes DROP COLUMN IF EXISTS cache_share_scope;
