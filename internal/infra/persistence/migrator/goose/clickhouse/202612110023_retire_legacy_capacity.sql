-- +goose Up
-- Offline cutover: never execute an inventory, capture or proof on a profile
-- that returns partial success. Do not silently override the installation policy.
SELECT throwIf(getSetting('read_overflow_mode')!='throw'
 OR getSetting('read_overflow_mode_leaf')!='throw'
 OR getSetting('result_overflow_mode')!='throw'
 OR getSetting('group_by_overflow_mode')!='throw'
 OR getSetting('sort_overflow_mode')!='throw'
 OR getSetting('distinct_overflow_mode')!='throw'
 OR getSetting('set_overflow_mode')!='throw'
 OR getSetting('join_overflow_mode')!='throw'
 OR getSetting('transfer_overflow_mode')!='throw'
 OR getSetting('timeout_overflow_mode')!='throw'
 OR getSetting('timeout_overflow_mode_leaf')!='throw'
 OR getSetting('final')!=0 OR getSetting('use_query_cache')!=0 OR getSetting('async_insert')!=0,
 'capacity upgrade requires complete synchronous reads and writes, no query cache and no implicit FINAL');
-- Require demonstrable unrestricted access inventory, including inherited roles.
-- Conservatively refuse policy/column/prefix SELECT scopes affecting the old
-- facts, raw snapshots or their new projections, including future table names.
WITH ['of_node_metric_snapshots','of_node_metric_capacity_hourly','of_node_metric_capacity_hourly_mv',
 'of_node_capacity_hours','of_node_capacity_samples','of_node_capacity_boundaries','of_node_capacity_retention',
 'of_node_capacity_raw_input_projection','of_node_capacity_samples_mv'] AS related
SELECT throwIf(
 (SELECT count() FROM system.grants WHERE (user_name=currentUser() OR has(enabledRoles(),ifNull(role_name,'')))
   AND toString(access_type) IN ('ALL','ACCESS MANAGEMENT','SHOW ACCESS') AND database IS NULL AND table IS NULL AND NOT is_partial_revoke)=0
 OR (SELECT count()>0 FROM system.row_policies WHERE database IN ('','*',currentDatabase(),'system')
     AND (table IN ('','*') OR arrayExists(n -> startsWith(n,trim(TRAILING '*' FROM table)),arrayConcat(related,['grants','row_policies','tables','parts','merges','mutations']))))
 OR (SELECT count()>0 FROM system.grants WHERE access_type='SELECT' AND (database IS NULL OR startsWith(currentDatabase(),trim(TRAILING '*' FROM ifNull(database,''))))
    AND (column IS NOT NULL OR table IS NOT NULL OR is_partial_revoke) AND (table IS NULL OR arrayExists(n -> startsWith(n,trim(TRAILING '*' FROM ifNull(table,''))),related))),
 'capacity upgrade requires complete access inventory and uniform read access across old and new tables; originals retained');

SELECT throwIf(count()!=2,'capacity offline write fences missing; stop every writer before retry')
 FROM system.tables WHERE database=currentDatabase() AND name IN ('of_node_metric_snapshots','of_node_metric_capacity_hourly')
 AND position(replaceAll(create_table_query,char(96),''),'CONSTRAINT of_capacity_offline CHECK 0')>0;

ALTER TABLE of_node_metric_snapshots ADD CONSTRAINT IF NOT EXISTS of_capacity_offline CHECK 0;
ALTER TABLE of_node_metric_capacity_hourly ADD CONSTRAINT IF NOT EXISTS of_capacity_offline CHECK 0;
SYSTEM STOP MERGES of_node_metric_snapshots;
SYSTEM STOP MERGES of_node_metric_capacity_hourly;
SYSTEM STOP MERGES of_node_capacity_hours;
SELECT throwIf((SELECT count() FROM system.merges WHERE database=currentDatabase() AND table IN ('of_node_metric_snapshots','of_node_metric_capacity_hourly','of_node_capacity_hours'))>0
 OR (SELECT count() FROM system.mutations WHERE database=currentDatabase() AND table IN ('of_node_metric_snapshots','of_node_metric_capacity_hourly','of_node_capacity_hours') AND NOT is_done)>0,
 'capacity upgrade requires old writers, merges and mutations to drain; retry while offline');
-- Cross-check the independent active-part inventory, per-part cardinality,
-- catalog estimate, and a real row scan (not an optimized metadata count).
SELECT throwIf(
 (SELECT count() FROM system.tables WHERE database=currentDatabase() AND name='of_node_metric_capacity_hourly' AND total_rows IS NOT NULL)!=1
 OR (SELECT total_rows FROM system.tables WHERE database=currentDatabase() AND name='of_node_metric_capacity_hourly')!=(SELECT sum(rows) FROM system.parts WHERE database=currentDatabase() AND table='of_node_metric_capacity_hourly' AND active)
 OR (SELECT count()>0 FROM (
  SELECT p FROM (
    SELECT name AS p,toInt128(rows) AS n FROM system.parts WHERE database=currentDatabase() AND table='of_node_metric_capacity_hourly' AND active
    UNION ALL SELECT _part AS p,-toInt128(count()) AS n FROM of_node_metric_capacity_hourly GROUP BY _part
  ) GROUP BY p HAVING sum(n)!=0
 )), 'capacity visible rows differ from physical parts of of_node_metric_capacity_hourly; no retirement') SETTINGS optimize_trivial_count_query=0;
-- Cross-check the independent active-part inventory, per-part cardinality,
-- catalog estimate, and a real row scan (not an optimized metadata count).
SELECT throwIf(
 (SELECT count() FROM system.tables WHERE database=currentDatabase() AND name='of_node_capacity_hours' AND total_rows IS NOT NULL)!=1
 OR (SELECT total_rows FROM system.tables WHERE database=currentDatabase() AND name='of_node_capacity_hours')!=(SELECT sum(rows) FROM system.parts WHERE database=currentDatabase() AND table='of_node_capacity_hours' AND active)
 OR (SELECT count()>0 FROM (
  SELECT p FROM (
    SELECT name AS p,toInt128(rows) AS n FROM system.parts WHERE database=currentDatabase() AND table='of_node_capacity_hours' AND active
    UNION ALL SELECT _part AS p,-toInt128(count()) AS n FROM of_node_capacity_hours GROUP BY _part
  ) GROUP BY p HAVING sum(n)!=0
 )), 'capacity visible rows differ from physical parts of of_node_capacity_hours; no retirement') SETTINGS optimize_trivial_count_query=0;
-- EXCEPT ALL is intentional: the complete rows (including every nullable
-- extrema and revision) and their multiplicity must match in both directions.
WITH expected AS (SELECT *,arrayJoin([false,true]) AS is_baseline FROM (SELECT node_id AS proof_node_id,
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
 FROM of_node_metric_capacity_hourly GROUP BY node_id,hour)),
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
