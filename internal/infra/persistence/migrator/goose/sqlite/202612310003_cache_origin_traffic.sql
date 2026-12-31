-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN origin_fetched BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE of_node_access_logs ADD COLUMN origin_bytes INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN origin_bytes;
ALTER TABLE of_node_access_logs DROP COLUMN origin_fetched;
