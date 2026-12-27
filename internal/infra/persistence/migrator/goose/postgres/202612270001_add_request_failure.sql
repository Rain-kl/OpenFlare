-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS error_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS error_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS origin_attempts BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS origin_attempts;
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS error_origin;
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS error_reason;
