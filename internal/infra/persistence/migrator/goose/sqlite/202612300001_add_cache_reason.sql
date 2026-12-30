-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN cache_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN cache_reason;
