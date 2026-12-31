-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS origin_fetched BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS origin_bytes BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS origin_bytes;
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS origin_fetched;
