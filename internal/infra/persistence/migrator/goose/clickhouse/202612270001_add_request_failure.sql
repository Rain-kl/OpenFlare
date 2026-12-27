-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS error_reason LowCardinality(String) DEFAULT '';
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS error_origin String DEFAULT '';
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS origin_attempts UInt32 DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS origin_attempts;
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS error_origin;
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS error_reason;
