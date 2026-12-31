-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN cache_purge_history TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE of_proxy_routes DROP COLUMN cache_purge_history;
