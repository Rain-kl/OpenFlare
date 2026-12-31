-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN cache_share_scope TEXT NOT NULL DEFAULT '';
ALTER TABLE of_proxy_routes ADD COLUMN cache_public_paths TEXT NOT NULL DEFAULT '[]';
ALTER TABLE of_proxy_routes ADD COLUMN cache_exclude_paths TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE of_proxy_routes DROP COLUMN cache_exclude_paths;
ALTER TABLE of_proxy_routes DROP COLUMN cache_public_paths;
ALTER TABLE of_proxy_routes DROP COLUMN cache_share_scope;
