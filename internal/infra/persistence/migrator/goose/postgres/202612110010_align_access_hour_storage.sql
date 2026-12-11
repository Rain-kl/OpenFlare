-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN rollup_input SMALLINT NOT NULL DEFAULT 1 CHECK (rollup_input IN (0,1));
CREATE TABLE of_access_hour_store (slot SMALLINT PRIMARY KEY NOT NULL CHECK (slot=1),origin TEXT COLLATE "C" NOT NULL CHECK (origin ~ '^[0-9a-f]{32}$'));
CREATE TABLE of_access_log_hourly (
    node_id TEXT COLLATE "C" NOT NULL, hour TIMESTAMPTZ NOT NULL, host TEXT COLLATE "C" NOT NULL,
    request_count BIGINT NOT NULL DEFAULT 0,
    error_count BIGINT NOT NULL DEFAULT 0,
    bytes_sent BIGINT NOT NULL DEFAULT 0,
    request_length BIGINT NOT NULL DEFAULT 0,
    owned_request_count BIGINT NOT NULL DEFAULT 0,
    owned_error_count BIGINT NOT NULL DEFAULT 0,
    owned_bytes_sent BIGINT NOT NULL DEFAULT 0,
    owned_request_length BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY(node_id,hour,host), CHECK (hour=date_trunc('hour',hour,'UTC') AND extract(epoch FROM hour) BETWEEN 0 AND 4294967295), CHECK (request_count BETWEEN 0 AND 9223372036854775807 AND error_count BETWEEN 0 AND 9223372036854775807 AND bytes_sent BETWEEN 0 AND 9223372036854775807 AND request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count BETWEEN 0 AND 9223372036854775807 AND owned_error_count BETWEEN 0 AND 9223372036854775807 AND owned_bytes_sent BETWEEN 0 AND 9223372036854775807 AND owned_request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count<=request_count AND owned_error_count<=error_count AND owned_bytes_sent<=bytes_sent AND owned_request_length<=request_length AND request_count>=error_count AND owned_request_count>=owned_error_count AND request_count-owned_request_count>=error_count-owned_error_count AND (request_count!=0 OR (bytes_sent=0 AND request_length=0)) AND (owned_request_count!=0 OR (owned_bytes_sent=0 AND owned_request_length=0)) AND (request_count!=owned_request_count OR (bytes_sent=owned_bytes_sent AND request_length=owned_request_length)))
);
CREATE INDEX idx_access_hour_clock ON of_access_log_hourly(hour,node_id,host);
CREATE TABLE of_access_hour_carry (
    hour_sec BIGINT NOT NULL CHECK (hour_sec BETWEEN 0 AND 4294967295 AND hour_sec%3600=0), node_id TEXT COLLATE "C" NOT NULL, host TEXT COLLATE "C" NOT NULL,
    origin TEXT COLLATE "C" NOT NULL CHECK (origin ~ '^[0-9a-f]{32}$'),
    request_count BIGINT NOT NULL DEFAULT 0,
    error_count BIGINT NOT NULL DEFAULT 0,
    bytes_sent BIGINT NOT NULL DEFAULT 0,
    request_length BIGINT NOT NULL DEFAULT 0,
    owned_request_count BIGINT NOT NULL DEFAULT 0,
    owned_error_count BIGINT NOT NULL DEFAULT 0,
    owned_bytes_sent BIGINT NOT NULL DEFAULT 0,
    owned_request_length BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY(hour_sec,node_id,host,origin), CHECK (request_count BETWEEN 0 AND 9223372036854775807 AND error_count BETWEEN 0 AND 9223372036854775807 AND bytes_sent BETWEEN 0 AND 9223372036854775807 AND request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count BETWEEN 0 AND 9223372036854775807 AND owned_error_count BETWEEN 0 AND 9223372036854775807 AND owned_bytes_sent BETWEEN 0 AND 9223372036854775807 AND owned_request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count<=request_count AND owned_error_count<=error_count AND owned_bytes_sent<=bytes_sent AND owned_request_length<=request_length AND request_count>=error_count AND owned_request_count>=owned_error_count AND request_count-owned_request_count>=error_count-owned_error_count AND (request_count!=0 OR (bytes_sent=0 AND request_length=0)) AND (owned_request_count!=0 OR (owned_bytes_sent=0 AND owned_request_length=0)) AND (request_count!=owned_request_count OR (bytes_sent=owned_bytes_sent AND request_length=owned_request_length)))
);
-- Statement transition tables aggregate a complete native batch, not one upsert per request.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION of_accumulate_access_hours() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM of_access_hour_store WHERE slot=1) THEN
        INSERT INTO of_access_log_hourly(node_id,hour,host,request_count, error_count, bytes_sent, request_length, owned_request_count, owned_error_count, owned_bytes_sent, owned_request_length)
        SELECT node_id,date_trunc('hour',logged_at,'UTC'),host,count(*), count(*) FILTER (WHERE status_code>=500), sum(bytes_sent), sum(request_length), count(*), count(*) FILTER (WHERE status_code>=500), sum(bytes_sent), sum(request_length)
        FROM new_logs WHERE rollup_input=1 AND logged_at>=date_trunc('hour',now(),'UTC')-interval '2160 hours'+interval '1 hour'
        GROUP BY 1,2,3 ORDER BY 1,2,3
        ON CONFLICT (node_id,hour,host) DO UPDATE SET request_count=of_access_log_hourly.request_count+excluded.request_count, error_count=of_access_log_hourly.error_count+excluded.error_count, bytes_sent=of_access_log_hourly.bytes_sent+excluded.bytes_sent, request_length=of_access_log_hourly.request_length+excluded.request_length, owned_request_count=of_access_log_hourly.owned_request_count+excluded.owned_request_count, owned_error_count=of_access_log_hourly.owned_error_count+excluded.owned_error_count, owned_bytes_sent=of_access_log_hourly.owned_bytes_sent+excluded.owned_bytes_sent, owned_request_length=of_access_log_hourly.owned_request_length+excluded.owned_request_length;
    END IF;
    RETURN NULL;
END; $$;
-- +goose StatementEnd
CREATE TRIGGER of_accumulate_access_hours AFTER INSERT ON of_node_access_logs
REFERENCING NEW TABLE AS new_logs FOR EACH STATEMENT EXECUTE FUNCTION of_accumulate_access_hours();
CREATE VIEW of_access_hour_contributions AS
SELECT CAST(extract(epoch FROM hour) AS BIGINT) AS hour_sec,node_id,host,origin,request_count, error_count, bytes_sent, request_length, owned_request_count, owned_error_count, owned_bytes_sent, owned_request_length FROM of_access_log_hourly CROSS JOIN of_access_hour_store
UNION ALL SELECT hour_sec,node_id,host,origin,request_count, error_count, bytes_sent, request_length, owned_request_count, owned_error_count, owned_bytes_sent, owned_request_length FROM of_access_hour_carry;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'Retained hourly counters: this migration is forward only'; END $$;
-- +goose StatementEnd
