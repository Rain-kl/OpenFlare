-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN cache_purge_generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_proxy_routes ADD COLUMN cache_advanced_json TEXT NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE of_proxy_routes DROP COLUMN cache_advanced_json;
ALTER TABLE of_proxy_routes DROP COLUMN cache_purge_generation;
