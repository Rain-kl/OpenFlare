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
-- Historical rows keep their source IDs; only new no-ID wire events use (node, UTC millisecond).
ALTER TABLE of_node_metric_snapshots ADD COLUMN IF NOT EXISTS capacity_natural_identity Bool DEFAULT false;
-- Side-by-side: the existing ClickHouse extrema table is left untouched.
CREATE TABLE IF NOT EXISTS of_node_capacity_hours (
    node_id              String,
    hour                 Int64,
    baseline             Bool DEFAULT false,
    source_algorithm     String,
    revision             Int64,
    cpu_usage_sum        Float64,
    cpu_usage_count      Int64,
    memory_usage_sum     Float64,
    memory_usage_count   Int64,
    network_rx_bytes     Int64,
    network_tx_bytes     Int64,
    disk_read_bytes      Int64,
    disk_write_bytes     Int64,
    network_rx_min       Nullable(Int64),
    network_rx_max       Nullable(Int64),
    network_tx_min       Nullable(Int64),
    network_tx_max       Nullable(Int64),
    disk_read_min        Nullable(Int64),
    disk_read_max        Nullable(Int64),
    disk_write_min       Nullable(Int64),
    disk_write_max       Nullable(Int64),
    CONSTRAINT valid_node CHECK (node_id <> ''),
    CONSTRAINT valid_hour CHECK (hour BETWEEN 0 AND 253402297200 AND hour % 3600 = 0),
    CONSTRAINT valid_source CHECK (source_algorithm IN ('adjacent-v1', 'ch-extrema-v1')),
    CONSTRAINT valid_extrema CHECK (
        (source_algorithm = 'adjacent-v1' AND network_rx_min IS NULL AND network_rx_max IS NULL AND network_tx_min IS NULL AND network_tx_max IS NULL AND disk_read_min IS NULL AND disk_read_max IS NULL AND disk_write_min IS NULL AND disk_write_max IS NULL) OR
        (source_algorithm = 'ch-extrema-v1' AND network_rx_min IS NOT NULL AND network_rx_max IS NOT NULL AND network_tx_min IS NOT NULL AND network_tx_max IS NOT NULL AND disk_read_min IS NOT NULL AND disk_read_max IS NOT NULL AND disk_write_min IS NOT NULL AND disk_write_max IS NOT NULL AND network_rx_min <= network_rx_max AND network_tx_min <= network_tx_max AND disk_read_min <= disk_read_max AND disk_write_min <= disk_write_max)
    ),
    CONSTRAINT positive_revision CHECK (revision > 0),
    CONSTRAINT valid_cpu CHECK (isFinite(cpu_usage_sum) AND cpu_usage_count > 0),
    CONSTRAINT valid_memory CHECK (isFinite(memory_usage_sum) AND memory_usage_count BETWEEN 0 AND cpu_usage_count AND (memory_usage_count > 0 OR memory_usage_sum = 0)),
    CONSTRAINT valid_counters CHECK (network_rx_bytes >= 0 AND network_tx_bytes >= 0 AND disk_read_bytes >= 0 AND disk_write_bytes >= 0)
)
ENGINE = ReplacingMergeTree(revision)
PARTITION BY intDiv(hour, 2592000)
ORDER BY (node_id, hour, baseline);

-- One durable cutoff even for nodes with no surviving samples or boundary counters.
CREATE TABLE IF NOT EXISTS of_node_capacity_retention (
    singleton Int64, keep_from_hour Int64,
    CONSTRAINT valid_floor CHECK (singleton=1 AND keep_from_hour BETWEEN 0 AND 253402297200 AND keep_from_hour%3600=0)
) ENGINE=ReplacingMergeTree(keep_from_hour) ORDER BY singleton;

-- Keep only capacity inputs after full raw metrics expire. Identical replay collapses;
-- divergent payloads for the same sample key must stay visible for fail-closed folding.
CREATE TABLE IF NOT EXISTS of_node_capacity_samples (
    node_id String, sample_ms Int64, sample_id Int64, cpu Float64,
    ram Int64, ram_total Int64, net_total_down Int64, net_total_up Int64,
    disk_read_bytes Int64, disk_write_bytes Int64,
    published_revision Int64 DEFAULT 0,
    CONSTRAINT valid_publication CHECK published_revision>=0,
    CONSTRAINT valid_sample_key CHECK (notEmpty(node_id) AND sample_ms BETWEEN 0 AND 253402300799999 AND sample_id >= 0),
    CONSTRAINT finite_cpu CHECK isFinite(cpu)
) ENGINE = ReplacingMergeTree(published_revision)
PARTITION BY intDiv(sample_ms, 2592000000)
PRIMARY KEY (node_id, sample_ms, sample_id)
ORDER BY (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes);

CREATE VIEW IF NOT EXISTS of_node_capacity_raw_input_projection SQL SECURITY INVOKER AS
SELECT node_id, toUnixTimestamp64Milli(captured_at) AS sample_ms, if(capacity_natural_identity,toInt64(0),if(id=0,toInt64(-1),accurateCast(id,'Int64'))) AS sample_id,
       cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes, captured_at AS raw_time
FROM of_node_metric_snapshots;

CREATE MATERIALIZED VIEW IF NOT EXISTS of_node_capacity_samples_mv TO of_node_capacity_samples AS
SELECT node_id, toUnixTimestamp64Milli(captured_at) AS sample_ms, if(capacity_natural_identity,toInt64(0),if(id=0,toInt64(-1),accurateCast(id,'Int64'))) AS sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes
FROM of_node_metric_snapshots WHERE toUnixTimestamp64Milli(captured_at) >= 1000*(SELECT coalesce(max(keep_from_hour),0) FROM of_node_capacity_retention);

-- Retention carry contains four cumulative endpoints only; never the expired sample identity, time, CPU or memory.
CREATE TABLE IF NOT EXISTS of_node_capacity_boundaries (
    node_id String, boundary_hour Int64, net_total_down Int64, net_total_up Int64, disk_read_bytes Int64, disk_write_bytes Int64,
    CONSTRAINT valid_boundary CHECK (notEmpty(node_id) AND boundary_hour BETWEEN 0 AND 253402297200 AND boundary_hour % 3600=0)
) ENGINE=ReplacingMergeTree()
PRIMARY KEY (node_id,boundary_hour)
ORDER BY (node_id,boundary_hour,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes);

-- +goose Down
-- Do not discard the raw identity marker while any live row depends on it.
SELECT throwIf(count()>0, 'capacity samples have source identities; downgrade refused') FROM (SELECT 1 FROM of_node_metric_snapshots WHERE capacity_natural_identity LIMIT 1);
DROP VIEW IF EXISTS of_node_capacity_samples_mv;
DROP VIEW IF EXISTS of_node_capacity_raw_input_projection;
ALTER TABLE of_node_metric_snapshots DROP COLUMN capacity_natural_identity;
-- Keep independently retained history. Downgraded readers ignore this table.
SELECT 1;
