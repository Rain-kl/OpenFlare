-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS cache_reason LowCardinality(String) DEFAULT '';

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS cache_reason;
