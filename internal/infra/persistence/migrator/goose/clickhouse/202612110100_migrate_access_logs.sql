-- +goose NO TRANSACTION
-- +goose Up
-- The time columns are sorting keys. Populate each replacement from the
-- live snapshot before publishing it. Never replay old events through the MV.
SELECT throwIf(
    (SELECT count() FROM of_node_access_logs__before_202612110100) != (SELECT count() FROM of_node_access_logs)
    OR (SELECT count() FROM w_user_access_logs__before_202612110100) != (SELECT count() FROM w_user_access_logs),
    'Access logs changed after backup; stop writers and verify both snapshots'
);
SELECT throwIf(count() > 0, 'Pending access-log mutations; retry after completion')
FROM system.mutations WHERE database = currentDatabase() AND table IN ('of_node_access_logs','w_user_access_logs') AND NOT is_done;
-- A filtered session can see matching subsets in the clones and originals.
-- Physical part counts include lightweight deletes, so inspect policies directly.
SELECT throwIf(count()>0, 'Access log migration requires unfiltered history')
FROM system.row_policies WHERE database IN ('','*',currentDatabase())
 AND (table IN ('','*') OR arrayExists(n -> startsWith(n,trim(TRAILING '*' FROM table)),
 ['of_node_access_logs','w_user_access_logs','of_node_access_logs__before_202612110100','w_user_access_logs__before_202612110100']))
SETTINGS read_overflow_mode='throw', timeout_overflow_mode='throw', use_query_cache=0;
-- On resume the view may already have been detached. Never overwrite a
-- custom pipeline or discard unrecognized source columns.
SELECT throwIf(count()>0, 'Unsupported access-hour materialized view')
FROM system.tables WHERE database=currentDatabase() AND name='of_access_log_hourly_mv'
AND (engine!='MaterializedView' OR position(create_table_query,concat(' TO ',database,'.of_access_log_hourly ('))=0
     OR replaceAll(as_select,concat(database,'.of_node_access_logs'),'SOURCE_TABLE')!='SELECT node_id, toStartOfHour(logged_at) AS hour, host, toUInt64(count()) AS request_count, toUInt64(countIf(status_code >= 500)) AS error_count, sum(bytes_sent) AS bytes_sent, sum(request_length) AS request_length FROM SOURCE_TABLE GROUP BY node_id, hour, host');
SELECT throwIf(count()>0, 'Unrecognized access log columns; preserve custom schema before upgrading')
FROM system.columns WHERE database=currentDatabase() AND (
 (table='of_node_access_logs' AND name NOT IN ('id','node_id','logged_at','remote_addr','region','host','path','user_agent','cache_status','status_code','bytes_sent','request_length','request_time_ms','created_at','waf_action','waf_audit','client_asn','tcp_rtt_us'))
 OR (table='w_user_access_logs' AND name NOT IN ('id','user_id','path','method','ip','user_agent','headers','status','latency','created_at')));
DROP VIEW IF EXISTS of_access_log_hourly_mv SYNC;

REPLACE TABLE of_node_access_logs (
    id UInt64,
    node_id String DEFAULT '',
    logged_at DateTime64(6, 'UTC'),
    remote_addr String DEFAULT '',
    region String DEFAULT '',
    host String DEFAULT '',
    path String DEFAULT '',
    user_agent String DEFAULT '',
    cache_status String DEFAULT '',
    status_code Int32 DEFAULT 0,
    bytes_sent UInt64 DEFAULT 0,
    request_length UInt64 DEFAULT 0,
    request_time_ms UInt32 DEFAULT 0,
    created_at DateTime64(6, 'UTC') DEFAULT now64(6, 'UTC'),
    waf_action LowCardinality(String) DEFAULT '',
    waf_audit String DEFAULT '',
    client_asn UInt32 DEFAULT 0,
    tcp_rtt_us UInt32 DEFAULT 0,
    CONSTRAINT log_bigint_range CHECK (id <= 9223372036854775807 AND bytes_sent <= 9223372036854775807 AND request_length <= 9223372036854775807)
) ENGINE = MergeTree
PARTITION BY toYYYYMM(logged_at)
ORDER BY (node_id, logged_at, remote_addr, host, path, status_code)
SETTINGS index_granularity = 8192
AS SELECT id, node_id, toDateTime64(logged_at, 6, 'UTC'), remote_addr, region, host, path,
          user_agent, cache_status, status_code, bytes_sent, request_length, request_time_ms,
          toDateTime64(created_at, 6, 'UTC'), waf_action, waf_audit, client_asn, tcp_rtt_us
FROM of_node_access_logs
SETTINGS read_overflow_mode='throw', timeout_overflow_mode='throw', max_partitions_per_insert_block=0;

SELECT throwIf((SELECT count() FROM of_node_access_logs) != (SELECT count() FROM of_node_access_logs__before_202612110100),
               'Incomplete migration of of_node_access_logs');

REPLACE TABLE w_user_access_logs (
    id UInt64,
    user_id UInt64 DEFAULT 0,
    path String DEFAULT '',
    method String DEFAULT '',
    ip String DEFAULT '',
    user_agent String DEFAULT '',
    headers String DEFAULT '',
    status Int32 DEFAULT 0,
    latency Int64 DEFAULT 0,
    created_at DateTime64(6, 'UTC') DEFAULT now64(6, 'UTC'),
    CONSTRAINT log_bigint_range CHECK (id <= 9223372036854775807 AND user_id <= 9223372036854775807)
) ENGINE = MergeTree
PARTITION BY toYYYYMM(created_at)
ORDER BY (created_at, ip, user_id)
SETTINGS index_granularity = 8192
AS SELECT id, user_id, path, method, ip, user_agent, headers, status, latency,
          toDateTime64(created_at, 6, 'UTC')
FROM w_user_access_logs
SETTINGS read_overflow_mode='throw', timeout_overflow_mode='throw', max_partitions_per_insert_block=0;

SELECT throwIf((SELECT count() FROM w_user_access_logs) != (SELECT count() FROM w_user_access_logs__before_202612110100),
               'Incomplete migration of w_user_access_logs');

CREATE MATERIALIZED VIEW IF NOT EXISTS of_access_log_hourly_mv
TO of_access_log_hourly
AS
SELECT
    node_id,
    toStartOfHour(logged_at) AS hour,
    host,
    toUInt64(count()) AS request_count,
    toUInt64(countIf(status_code >= 500)) AS error_count,
    sum(bytes_sent) AS bytes_sent,
    sum(request_length) AS request_length
FROM of_node_access_logs
GROUP BY node_id, hour, host;

-- +goose Down
SELECT throwIf(1, 'Restore the previous access log tables from the verified backups');
