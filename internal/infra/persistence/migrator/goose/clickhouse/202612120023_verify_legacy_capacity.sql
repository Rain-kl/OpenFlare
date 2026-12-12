-- +goose Up
-- EXCEPT ALL is intentional: the complete rows (including every nullable
-- extrema and revision) and their multiplicity must match in both directions.
WITH expected AS (SELECT *,arrayJoin([false,true]) AS is_baseline FROM of_node_capacity_seed_202612120021),
 actual AS (SELECT node_id,hour,source_algorithm,revision,cpu_usage_sum,cpu_usage_count,memory_usage_sum,memory_usage_count,network_rx_bytes,network_tx_bytes,disk_read_bytes,disk_write_bytes,network_rx_min,network_rx_max,network_tx_min,network_tx_max,disk_read_min,disk_read_max,disk_write_min,disk_write_max,baseline FROM of_node_capacity_hours FINAL)
SELECT throwIf(
 (SELECT count() FROM ((SELECT * FROM expected) EXCEPT ALL (SELECT * FROM actual)))>0
 OR (SELECT count() FROM ((SELECT * FROM actual) EXCEPT ALL (SELECT * FROM expected)))>0
 OR (SELECT count() FROM ((SELECT DISTINCT node_id,hour,source_algorithm,revision,cpu_usage_sum,cpu_usage_count,memory_usage_sum,memory_usage_count,network_rx_bytes,network_tx_bytes,disk_read_bytes,disk_write_bytes,network_rx_min,network_rx_max,network_tx_min,network_tx_max,disk_read_min,disk_read_max,disk_write_min,disk_write_max,baseline FROM of_node_capacity_hours) EXCEPT ALL (SELECT * FROM expected)))>0,
 'capacity complete payload or bucket multiplicity differs: original retained');
-- Only the same raw projection can carry its old-MV credit. Repeating a
-- partially completed seed may create physical duplicate versions: compare
-- logical full signatures + exact revision in both directions before retirement.
ALTER TABLE of_node_capacity_samples ADD CONSTRAINT IF NOT EXISTS of_capacity_verified CHECK 0;
WITH (intDiv(toInt64(toUnixTimestamp(now())),3600)-719)*3600000 AS floor_ms,
 expected AS (SELECT DISTINCT node_id,sample_ms,sample_id,cpu,ram,ram_total,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes,if((node_id,intDiv(sample_ms,3600000)*3600) IN (SELECT node_id,hour FROM of_node_capacity_hours FINAL WHERE baseline),toInt64(1),toInt64(0)) AS rev
  FROM of_node_capacity_raw_input_projection WHERE sample_ms>=floor_ms),
 actual AS (SELECT node_id,sample_ms,sample_id,cpu,ram,ram_total,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes,published_revision FROM of_node_capacity_samples FINAL WHERE sample_ms>=floor_ms)
SELECT throwIf((SELECT count() FROM ((SELECT * FROM expected) EXCEPT DISTINCT (SELECT * FROM actual)))>0
 OR (SELECT count() FROM ((SELECT * FROM actual) EXCEPT DISTINCT (SELECT * FROM expected)))>0,
 'capacity covered identities or revisions differ from frozen raw: original retained');
-- Keep the verified output immutable until the separately versioned, restartable retirement.
ALTER TABLE of_node_capacity_hours ADD CONSTRAINT IF NOT EXISTS of_capacity_verified CHECK 0;
-- +goose Down
SELECT 1;
