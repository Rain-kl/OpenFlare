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

ALTER TABLE of_node_metric_snapshots ADD CONSTRAINT IF NOT EXISTS of_capacity_offline CHECK 0;
ALTER TABLE of_node_metric_capacity_hourly ADD CONSTRAINT IF NOT EXISTS of_capacity_offline CHECK 0;
SYSTEM STOP MERGES of_node_metric_snapshots;
SYSTEM STOP MERGES of_node_metric_capacity_hourly;
SYSTEM STOP MERGES of_node_capacity_hours;
SELECT throwIf((SELECT count() FROM system.merges WHERE database=currentDatabase() AND table IN ('of_node_metric_snapshots','of_node_metric_capacity_hourly','of_node_capacity_hours'))>0
 OR (SELECT count() FROM system.mutations WHERE database=currentDatabase() AND table IN ('of_node_metric_snapshots','of_node_metric_capacity_hourly','of_node_capacity_hours') AND NOT is_done)>0,
 'capacity upgrade requires old writers, merges and mutations to drain; retry while offline');

SELECT throwIf(count()!=2,'capacity offline write fences missing; stop every writer before retry')
 FROM system.tables WHERE database=currentDatabase() AND name IN ('of_node_metric_snapshots','of_node_metric_capacity_hourly')
 AND position(replaceAll(create_table_query,char(96),''),'CONSTRAINT of_capacity_offline CHECK 0')>0;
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
-- +goose Down
SELECT throwIf(1,'offline migration interrupted: restore the verified pre-upgrade backup rather than re-enabling a retired writer');
