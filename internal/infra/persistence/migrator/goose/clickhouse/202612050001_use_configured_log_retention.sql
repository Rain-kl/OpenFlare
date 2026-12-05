-- +goose Up
ALTER TABLE of_node_access_logs REMOVE TTL;
ALTER TABLE w_user_access_logs REMOVE TTL;
ALTER TABLE of_node_metric_snapshots REMOVE TTL;
ALTER TABLE of_node_ping_records REMOVE TTL;
ALTER TABLE of_network_quality_samples REMOVE TTL;
ALTER TABLE of_dns_metric_snapshots REMOVE TTL;
ALTER TABLE of_compute_metric_snapshots REMOVE TTL;

-- +goose Down
-- Restoring fixed TTLs would expire rows kept by a longer configured retention period.
SELECT 1;
