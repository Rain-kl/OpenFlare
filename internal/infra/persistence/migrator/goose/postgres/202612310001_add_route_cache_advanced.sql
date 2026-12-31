-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN IF NOT EXISTS cache_purge_generation BIGINT NOT NULL DEFAULT 0;
ALTER TABLE of_proxy_routes ADD COLUMN IF NOT EXISTS cache_advanced_json TEXT NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE of_proxy_routes DROP COLUMN IF EXISTS cache_advanced_json;
ALTER TABLE of_proxy_routes DROP COLUMN IF EXISTS cache_purge_generation;
