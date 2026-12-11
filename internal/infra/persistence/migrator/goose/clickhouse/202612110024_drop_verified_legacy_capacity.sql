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

-- Step 023 is the durable proof under the raw and old-table write fences.
-- All following drops are idempotent: no data-carrying stage or renamed backup.
SELECT throwIf(count()!=2,'capacity verified-table fence missing; original retained')
 FROM system.tables WHERE database=currentDatabase() AND name IN ('of_node_capacity_hours','of_node_capacity_samples')
 AND position(replaceAll(create_table_query,char(96),''),'CONSTRAINT of_capacity_verified CHECK 0')>0;
DROP VIEW IF EXISTS of_node_metric_capacity_hourly_mv SYNC;
DROP TABLE IF EXISTS of_node_metric_capacity_hourly SYNC;
-- +goose Down
SELECT throwIf(1,'legacy capacity retirement is forward only; restore the pre-upgrade backup for old software');
