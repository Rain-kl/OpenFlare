-- +goose Up
ALTER TABLE of_node_access_logs
    ALTER COLUMN request_time_ms TYPE BIGINT,
    ALTER COLUMN tcp_rtt_us TYPE BIGINT;

-- +goose Down
ALTER TABLE of_node_access_logs
    ALTER COLUMN request_time_ms TYPE INTEGER,
    ALTER COLUMN tcp_rtt_us TYPE INTEGER;
