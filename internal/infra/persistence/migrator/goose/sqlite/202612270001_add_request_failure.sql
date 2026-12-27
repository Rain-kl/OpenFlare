-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN error_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE of_node_access_logs ADD COLUMN error_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE of_node_access_logs ADD COLUMN origin_attempts INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN origin_attempts;
ALTER TABLE of_node_access_logs DROP COLUMN error_origin;
ALTER TABLE of_node_access_logs DROP COLUMN error_reason;
