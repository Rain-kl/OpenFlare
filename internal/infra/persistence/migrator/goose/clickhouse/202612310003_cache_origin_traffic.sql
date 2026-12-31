-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS origin_fetched Bool DEFAULT false;
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS origin_bytes UInt64 DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS origin_bytes;
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS origin_fetched;
