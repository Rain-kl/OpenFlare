-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN origin_tcp_rtt_us INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN origin_tcp_rtt_us;
