-- +goose Up
ALTER TABLE of_node_metric_snapshots ADD CONSTRAINT IF NOT EXISTS of_capacity_offline CHECK 0;
ALTER TABLE of_node_metric_capacity_hourly ADD CONSTRAINT IF NOT EXISTS of_capacity_offline CHECK 0;
-- A background merge can change a sum of per-part extrema even with
-- all writers offline. Capture the exact legacy report once for both steps.
CREATE OR REPLACE TABLE of_node_capacity_seed_202612120021
ENGINE=MergeTree ORDER BY (proof_node_id,proof_hour)
AS SELECT node_id AS proof_node_id,
 toInt64(toUnixTimestamp(hour)) AS proof_hour,
 'ch-extrema-v1' AS proof_source_algorithm,
 toInt64(1) AS proof_revision,
 sum(cpu_usage_sum) AS proof_cpu_usage_sum,
 accurateCast(sum(toInt128(cpu_usage_count)),'Int64') AS proof_cpu_usage_count,
 sum(memory_usage_sum) AS proof_memory_usage_sum,
 accurateCast(sum(toInt128(memory_usage_count)),'Int64') AS proof_memory_usage_count,
 accurateCast(sum(greatest(toInt128(network_rx_max)-toInt128(network_rx_min),0)),'Int64') AS proof_network_rx_bytes,
 accurateCast(sum(greatest(toInt128(network_tx_max)-toInt128(network_tx_min),0)),'Int64') AS proof_network_tx_bytes,
 accurateCast(sum(greatest(toInt128(disk_read_max)-toInt128(disk_read_min),0)),'Int64') AS proof_disk_read_bytes,
 accurateCast(sum(greatest(toInt128(disk_write_max)-toInt128(disk_write_min),0)),'Int64') AS proof_disk_write_bytes,
 min(network_rx_min) AS proof_network_rx_min,
 max(network_rx_max) AS proof_network_rx_max,
 min(network_tx_min) AS proof_network_tx_min,
 max(network_tx_max) AS proof_network_tx_max,
 min(disk_read_min) AS proof_disk_read_min,
 max(disk_read_max) AS proof_disk_read_max,
 min(disk_write_min) AS proof_disk_write_min,
 max(disk_write_max) AS proof_disk_write_max
 FROM of_node_metric_capacity_hourly GROUP BY node_id,hour;
-- +goose Down
SELECT throwIf(1,'Resume offline migration before allowing new writes');
