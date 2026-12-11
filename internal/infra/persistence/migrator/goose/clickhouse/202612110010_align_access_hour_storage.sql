-- +goose Up
-- Verify the shipped or already-upgraded MV before the first write. Do not
-- replace a custom predicate, target, summing-column list or retention policy.
SELECT throwIf(countIf(name='of_access_log_hourly' AND startsWith(engine_full,'SummingMergeTree PARTITION BY toYYYYMM(hour) ORDER BY (node_id, hour, host) TTL hour + toIntervalDay(90) SETTINGS ')) != 1, 'Unsupported access-hour engine or TTL'),
       throwIf(countIf(name='of_access_log_hourly_mv' AND engine='MaterializedView' AND position(create_table_query,concat(' TO ', database,'.of_access_log_hourly ('))>0 AND replaceAll(as_select,concat(database,'.of_node_access_logs'),'SOURCE_TABLE') IN (
          'SELECT node_id, toStartOfHour(logged_at) AS hour, host, toUInt64(count()) AS request_count, toUInt64(countIf(status_code >= 500)) AS error_count, sum(bytes_sent) AS bytes_sent, sum(request_length) AS request_length FROM SOURCE_TABLE GROUP BY node_id, hour, host',
          'SELECT raw.node_id, toStartOfHour(raw.logged_at) AS hour, raw.host, count() AS request_count, countIf(status_code >= 500) AS error_count, sum(toUInt128(raw.bytes_sent)) AS bytes_sent, sum(toUInt128(raw.request_length)) AS request_length, count() AS owned_request_count, countIf(status_code >= 500) AS owned_error_count, sum(toUInt128(raw.bytes_sent)) AS owned_bytes_sent, sum(toUInt128(raw.request_length)) AS owned_request_length FROM SOURCE_TABLE AS raw WHERE raw.rollup_input = 1 GROUP BY raw.node_id, hour, raw.host'
       ))!=1, 'Unsupported access-hour materialized view')
FROM system.tables WHERE database=currentDatabase();
-- CHECK constraints are not retroactive in ClickHouse. Check even physically
-- retained past-TTL rows before modifying the source table or its MV.
SELECT throwIf(count()>0, 'Existing access-hour key is not a whole UTC hour')
FROM (SELECT hour FROM of_access_log_hourly WHERE toUnixTimestamp(hour)%3600!=0 LIMIT 1)
SETTINGS read_overflow_mode='throw',timeout_overflow_mode='throw';
SELECT throwIf(count()>0, 'Existing access-hour counters exceed the portable domain')
FROM (
 SELECT node_id,hour,host FROM of_access_log_hourly WHERE hour+INTERVAL 90 DAY>now()
 GROUP BY node_id,hour,host
 HAVING greatest(sum(toInt256(request_count)),sum(toInt256(error_count)),sum(toInt256(bytes_sent)),sum(toInt256(request_length)))>9223372036854775807
 OR sum(toInt256(error_count))>sum(toInt256(request_count))
 OR (sum(toInt256(request_count))=0 AND (sum(toInt256(bytes_sent))!=0 OR sum(toInt256(request_length))!=0))
 LIMIT 1
) SETTINGS read_overflow_mode='throw',group_by_overflow_mode='throw',timeout_overflow_mode='throw';
ALTER TABLE of_node_access_logs ADD COLUMN IF NOT EXISTS rollup_input UInt8 DEFAULT 1, ADD CONSTRAINT IF NOT EXISTS access_rollup_input CHECK rollup_input IN (0,1);
ALTER TABLE of_access_log_hourly MODIFY COLUMN request_count UInt128, MODIFY COLUMN error_count UInt128, MODIFY COLUMN bytes_sent UInt128, MODIFY COLUMN request_length UInt128, ADD COLUMN IF NOT EXISTS owned_request_count UInt128 DEFAULT 0, ADD COLUMN IF NOT EXISTS owned_error_count UInt128 DEFAULT 0, ADD COLUMN IF NOT EXISTS owned_bytes_sent UInt128 DEFAULT 0, ADD COLUMN IF NOT EXISTS owned_request_length UInt128 DEFAULT 0, ADD CONSTRAINT IF NOT EXISTS access_hour_key CHECK toUnixTimestamp(hour)%3600=0, ADD CONSTRAINT IF NOT EXISTS access_hour_domain CHECK request_count BETWEEN 0 AND 9223372036854775807 AND error_count BETWEEN 0 AND 9223372036854775807 AND bytes_sent BETWEEN 0 AND 9223372036854775807 AND request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count BETWEEN 0 AND 9223372036854775807 AND owned_error_count BETWEEN 0 AND 9223372036854775807 AND owned_bytes_sent BETWEEN 0 AND 9223372036854775807 AND owned_request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count<=request_count AND owned_error_count<=error_count AND owned_bytes_sent<=bytes_sent AND owned_request_length<=request_length AND request_count>=error_count AND owned_request_count>=owned_error_count AND request_count-owned_request_count>=error_count-owned_error_count AND (request_count!=0 OR (bytes_sent=0 AND request_length=0)) AND (owned_request_count!=0 OR (owned_bytes_sent=0 AND owned_request_length=0)) AND (request_count!=owned_request_count OR (bytes_sent=owned_bytes_sent AND request_length=owned_request_length));
CREATE TABLE IF NOT EXISTS of_access_hour_store (slot UInt8,origin String,CONSTRAINT valid_identity CHECK slot=1 AND match(origin,'^[0-9a-f]{32}$')) ENGINE=MergeTree ORDER BY slot;
CREATE TABLE IF NOT EXISTS of_access_hour_carry (
    hour_sec Int64, node_id String, host String, origin String,
    request_count UInt64 DEFAULT 0,
    error_count UInt64 DEFAULT 0,
    bytes_sent UInt64 DEFAULT 0,
    request_length UInt64 DEFAULT 0,
    owned_request_count UInt64 DEFAULT 0,
    owned_error_count UInt64 DEFAULT 0,
    owned_bytes_sent UInt64 DEFAULT 0,
    owned_request_length UInt64 DEFAULT 0,
    CONSTRAINT valid_key CHECK hour_sec BETWEEN 0 AND 4294967295 AND hour_sec%3600=0 AND match(origin,'^[0-9a-f]{32}$'),
    CONSTRAINT valid_counters CHECK request_count BETWEEN 0 AND 9223372036854775807 AND error_count BETWEEN 0 AND 9223372036854775807 AND bytes_sent BETWEEN 0 AND 9223372036854775807 AND request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count BETWEEN 0 AND 9223372036854775807 AND owned_error_count BETWEEN 0 AND 9223372036854775807 AND owned_bytes_sent BETWEEN 0 AND 9223372036854775807 AND owned_request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count<=request_count AND owned_error_count<=error_count AND owned_bytes_sent<=bytes_sent AND owned_request_length<=request_length AND request_count>=error_count AND owned_request_count>=owned_error_count AND request_count-owned_request_count>=error_count-owned_error_count AND (request_count!=0 OR (bytes_sent=0 AND request_length=0)) AND (owned_request_count!=0 OR (owned_bytes_sent=0 AND owned_request_length=0)) AND (request_count!=owned_request_count OR (bytes_sent=owned_bytes_sent AND request_length=owned_request_length))
) ENGINE=ReplacingMergeTree(request_count) PARTITION BY intDiv(hour_sec,2592000) ORDER BY (hour_sec,node_id,host,origin)
TTL toDateTime(hour_sec,'UTC') + INTERVAL 90 DAY;
ALTER TABLE of_access_log_hourly_mv MODIFY QUERY SELECT raw.node_id,toStartOfHour(raw.logged_at) AS hour,raw.host,count() AS request_count, countIf(status_code>=500) AS error_count, sum(toUInt128(raw.bytes_sent)) AS bytes_sent, sum(toUInt128(raw.request_length)) AS request_length, count() AS owned_request_count, countIf(status_code>=500) AS owned_error_count, sum(toUInt128(raw.bytes_sent)) AS owned_bytes_sent, sum(toUInt128(raw.request_length)) AS owned_request_length
FROM of_node_access_logs AS raw WHERE raw.rollup_input=1 GROUP BY raw.node_id,hour,raw.host;
CREATE VIEW IF NOT EXISTS of_access_hour_contributions AS
SELECT toInt64(toUnixTimestamp(hour)) AS hour_sec,node_id,host,origin,accurateCast(sum(toInt256(request_count)), 'Int64') AS request_count, accurateCast(sum(toInt256(error_count)), 'Int64') AS error_count, accurateCast(sum(toInt256(bytes_sent)), 'Int64') AS bytes_sent, accurateCast(sum(toInt256(request_length)), 'Int64') AS request_length, accurateCast(sum(toInt256(owned_request_count)), 'Int64') AS owned_request_count, accurateCast(sum(toInt256(owned_error_count)), 'Int64') AS owned_error_count, accurateCast(sum(toInt256(owned_bytes_sent)), 'Int64') AS owned_bytes_sent, accurateCast(sum(toInt256(owned_request_length)), 'Int64') AS owned_request_length
FROM of_access_log_hourly CROSS JOIN of_access_hour_store GROUP BY hour,node_id,host,origin
UNION ALL SELECT hour_sec,node_id,host,origin,accurateCast(c.1,'Int64') AS request_count, accurateCast(c.2,'Int64') AS error_count, accurateCast(c.3,'Int64') AS bytes_sent, accurateCast(c.4,'Int64') AS request_length, accurateCast(c.5,'Int64') AS owned_request_count, accurateCast(c.6,'Int64') AS owned_error_count, accurateCast(c.7,'Int64') AS owned_bytes_sent, accurateCast(c.8,'Int64') AS owned_request_length
FROM (SELECT hour_sec,node_id,host,origin,argMax(tuple(request_count,error_count,bytes_sent,request_length,owned_request_count,owned_error_count,owned_bytes_sent,owned_request_length),request_count) c FROM of_access_hour_carry GROUP BY hour_sec,node_id,host,origin);

-- +goose Down
SELECT throwIf(1, 'Retained hourly counters: this migration is forward only');
