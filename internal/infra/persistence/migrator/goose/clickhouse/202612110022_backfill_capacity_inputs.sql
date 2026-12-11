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
SELECT throwIf(count()!=1, 'capacity migration requires the standard historical engine, key and 30-day TTL')
 FROM system.tables WHERE database=currentDatabase() AND name='of_node_metric_capacity_hourly'
 AND engine='AggregatingMergeTree' AND sorting_key='node_id, hour' AND partition_key='toYYYYMM(hour)'
 AND endsWith(replaceRegexpAll(engine_full,'[[:space:]]',''),'TTLhour+toIntervalDay(30)SETTINGSindex_granularity=8192');
SELECT throwIf(groupArray(name)!=['node_id','hour','cpu_usage_sum','cpu_usage_count','memory_usage_sum','memory_usage_count','network_rx_min','network_rx_max','network_tx_min','network_tx_max','disk_read_min','disk_read_max','disk_write_min','disk_write_max'] OR groupArray(type)!=['String','DateTime','SimpleAggregateFunction(sum, Float64)','SimpleAggregateFunction(sum, UInt64)','SimpleAggregateFunction(sum, Float64)','SimpleAggregateFunction(sum, UInt64)','SimpleAggregateFunction(min, Int64)','SimpleAggregateFunction(max, Int64)','SimpleAggregateFunction(min, Int64)','SimpleAggregateFunction(max, Int64)','SimpleAggregateFunction(min, Int64)','SimpleAggregateFunction(max, Int64)','SimpleAggregateFunction(min, Int64)','SimpleAggregateFunction(max, Int64)'],'capacity migration refused unknown historical columns')
 FROM (SELECT name,type FROM system.columns WHERE database=currentDatabase() AND table='of_node_metric_capacity_hourly' ORDER BY position);

SELECT throwIf(count()!=1, 'capacity upgrade refused an unknown legacy materialized view definition or target')
 FROM system.tables WHERE database=currentDatabase() AND name='of_node_metric_capacity_hourly_mv'
 AND engine='MaterializedView' AND lower(hex(SHA256(replaceAll(as_select,concat(currentDatabase(),'.'),''))))='31f6d6259ada7c165615ffce0f264c29c27ed1db139a4c439562e196575535c5'
 AND position(replaceAll(create_table_query,char(96),''),concat(' TO ',currentDatabase(),'.of_node_metric_capacity_hourly '))>0;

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
 (SELECT count() FROM system.tables WHERE database=currentDatabase() AND name='of_node_metric_snapshots' AND total_rows IS NOT NULL)!=1
 OR (SELECT total_rows FROM system.tables WHERE database=currentDatabase() AND name='of_node_metric_snapshots')!=(SELECT sum(rows) FROM system.parts WHERE database=currentDatabase() AND table='of_node_metric_snapshots' AND active)
 OR (SELECT count()>0 FROM (
  SELECT p FROM (
    SELECT name AS p,toInt128(rows) AS n FROM system.parts WHERE database=currentDatabase() AND table='of_node_metric_snapshots' AND active
    UNION ALL SELECT _part AS p,-toInt128(count()) AS n FROM of_node_metric_snapshots GROUP BY _part
  ) GROUP BY p HAVING sum(n)!=0
 )), 'capacity visible rows differ from physical parts of of_node_metric_snapshots; no retirement') SETTINGS optimize_trivial_count_query=0;
-- A retained raw row is not automatically evidence that the old MV counted
-- it (e.g. raw and MV restored at different times). Expired observations may
-- be absent, but a subset must fit both memory populations, all four extrema,
-- and a fully observed population's old floating sum (allow reduction error).
WITH raw AS (
 SELECT node_id,toStartOfHour(captured_at) AS h,toInt128(count()) AS n,toInt128(countIf(ram_total>0)) AS valid,
 sum(cpu) AS cp,sum(abs(cpu)) AS acp,sum(if(ram_total>0,ram*100.0/ram_total,0)) AS mem,sum(abs(if(ram_total>0,ram*100.0/ram_total,0))) AS amem,
 min(net_total_down) AS lo0,max(net_total_down) AS hi0,
 min(net_total_up) AS lo1,max(net_total_up) AS hi1,
 min(disk_read_bytes) AS lo2,max(disk_read_bytes) AS hi2,
 min(disk_write_bytes) AS lo3,max(disk_write_bytes) AS hi3
 FROM of_node_metric_snapshots GROUP BY node_id,h
), old AS (
 SELECT node_id,hour AS h,sum(toInt128(cpu_usage_count)) AS pop,sum(toInt128(memory_usage_count)) AS known,
 sum(cpu_usage_sum) AS old_cp,sum(memory_usage_sum) AS old_mem,
 min(network_rx_min) AS min0,max(network_rx_max) AS max0,
 min(network_tx_min) AS min1,max(network_tx_max) AS max1,
 min(disk_read_min) AS min2,max(disk_read_max) AS max2,
 min(disk_write_min) AS min3,max(disk_write_max) AS max3
 FROM of_node_metric_capacity_hourly GROUP BY node_id,h
)
SELECT throwIf(count()>0,'retained raw capacity contradicts the old MV: no rows marked covered and original retained')
 FROM raw INNER JOIN old USING(node_id,h)
 WHERE valid>known OR n-valid>pop-known
 OR (n=pop AND abs(cp-old_cp)>1.7763568394002505e-15*toFloat64(n+1)*acp+1e-307*toFloat64(n+1) AND n<1125899906842623)
 OR (valid=known AND abs(mem-old_mem)>1.7763568394002505e-15*toFloat64(valid+1)*amem+1e-307*toFloat64(valid+1) AND valid<1125899906842623)
 OR lo0<min0 OR hi0>max0 OR toInt128(lo0>min0)+toInt128(hi0<max0)>pop-n
 OR lo1<min1 OR hi1>max1 OR toInt128(lo1>min1)+toInt128(hi1<max1)>pop-n
 OR lo2<min2 OR hi2>max2 OR toInt128(lo2>min2)+toInt128(hi2<max2)>pop-n
 OR lo3<min3 OR hi3>max3 OR toInt128(lo3>min3)+toInt128(hi3<max3)>pop-n;
INSERT INTO of_node_capacity_hours (node_id,hour,source_algorithm,revision,cpu_usage_sum,cpu_usage_count,memory_usage_sum,memory_usage_count,network_rx_bytes,network_tx_bytes,disk_read_bytes,disk_write_bytes,network_rx_min,network_rx_max,network_tx_min,network_tx_max,disk_read_min,disk_read_max,disk_write_min,disk_write_max,baseline) SELECT *,arrayJoin([false,true]) AS is_baseline FROM (SELECT node_id AS proof_node_id,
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
 FROM of_node_metric_capacity_hourly GROUP BY node_id,hour);
INSERT INTO of_node_capacity_samples (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes,published_revision) SELECT node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes,if((node_id,intDiv(sample_ms,3600000)*3600) IN (SELECT node_id,hour FROM of_node_capacity_hours WHERE baseline),toInt64(1),toInt64(0)) FROM of_node_capacity_raw_input_projection WHERE sample_ms >= (intDiv(toInt64(toUnixTimestamp(now())),3600)-719)*3600000;
-- Preserve the counter edge into the first retained bucket without copying
-- expired IDs, timestamps or usage measurements. An opaque hour is a barrier.
INSERT INTO of_node_capacity_boundaries
 (node_id,boundary_hour,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes)
 WITH bounds AS (SELECT (intDiv(toInt64(toUnixTimestamp(now())),3600)-719)*3600 AS cut),
 retained AS (SELECT DISTINCT node_id FROM of_node_capacity_samples WHERE sample_ms>=1000*(SELECT cut FROM bounds)),
 older AS (
 SELECT node_id,sample_ms,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes,
 dense_rank() OVER(PARTITION BY node_id ORDER BY sample_ms DESC,sample_id DESC) AS ord
 FROM of_node_capacity_raw_input_projection WHERE node_id IN (SELECT node_id FROM retained)
 AND sample_ms<1000*(SELECT cut FROM bounds)
 ), barriers AS (
 SELECT node_id,(max(hour)+3600)*1000 AS min_known_ms FROM of_node_capacity_hours WHERE baseline AND hour<(SELECT cut FROM bounds) GROUP BY node_id
 )
 SELECT DISTINCT node_id,(SELECT cut FROM bounds),net_total_down,net_total_up,disk_read_bytes,disk_write_bytes
 FROM older LEFT JOIN barriers USING(node_id) WHERE ord=1 AND sample_ms>=coalesce(min_known_ms,0);
-- +goose Down
SELECT 1;
