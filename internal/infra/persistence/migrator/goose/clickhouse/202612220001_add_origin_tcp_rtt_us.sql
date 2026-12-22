-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS origin_tcp_rtt_us UInt32 DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN IF EXISTS origin_tcp_rtt_us;
