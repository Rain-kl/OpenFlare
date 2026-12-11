-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN rollup_input SMALLINT NOT NULL DEFAULT 1 CHECK (rollup_input IN (0,1));
CREATE TABLE of_access_hour_store (slot SMALLINT PRIMARY KEY NOT NULL CHECK (slot=1),origin TEXT NOT NULL CHECK (length(origin)=32 AND origin NOT GLOB '*[^0-9a-f]*'));
CREATE TABLE of_access_log_hourly (
    node_id TEXT NOT NULL, hour INTEGER NOT NULL, host TEXT NOT NULL,
    request_count INTEGER NOT NULL DEFAULT 0,
    error_count INTEGER NOT NULL DEFAULT 0,
    bytes_sent INTEGER NOT NULL DEFAULT 0,
    request_length INTEGER NOT NULL DEFAULT 0,
    owned_request_count INTEGER NOT NULL DEFAULT 0,
    owned_error_count INTEGER NOT NULL DEFAULT 0,
    owned_bytes_sent INTEGER NOT NULL DEFAULT 0,
    owned_request_length INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(node_id,hour,host), CHECK (typeof(hour)='integer' AND hour BETWEEN 0 AND 4294967295 AND hour%3600=0), CHECK (request_count BETWEEN 0 AND 9223372036854775807 AND error_count BETWEEN 0 AND 9223372036854775807 AND bytes_sent BETWEEN 0 AND 9223372036854775807 AND request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count BETWEEN 0 AND 9223372036854775807 AND owned_error_count BETWEEN 0 AND 9223372036854775807 AND owned_bytes_sent BETWEEN 0 AND 9223372036854775807 AND owned_request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count<=request_count AND owned_error_count<=error_count AND owned_bytes_sent<=bytes_sent AND owned_request_length<=request_length AND request_count>=error_count AND owned_request_count>=owned_error_count AND request_count-owned_request_count>=error_count-owned_error_count AND (request_count!=0 OR (bytes_sent=0 AND request_length=0)) AND (owned_request_count!=0 OR (owned_bytes_sent=0 AND owned_request_length=0)) AND (request_count!=owned_request_count OR (bytes_sent=owned_bytes_sent AND request_length=owned_request_length)) AND typeof(request_count)='integer' AND typeof(error_count)='integer' AND typeof(bytes_sent)='integer' AND typeof(request_length)='integer' AND typeof(owned_request_count)='integer' AND typeof(owned_error_count)='integer' AND typeof(owned_bytes_sent)='integer' AND typeof(owned_request_length)='integer')
);
CREATE INDEX idx_access_hour_clock ON of_access_log_hourly(hour,node_id,host);
CREATE TABLE of_access_hour_carry (
    hour_sec INTEGER NOT NULL CHECK (typeof(hour_sec)='integer' AND hour_sec BETWEEN 0 AND 4294967295 AND hour_sec%3600=0), node_id TEXT NOT NULL, host TEXT NOT NULL,
    origin TEXT NOT NULL CHECK (length(origin)=32 AND origin NOT GLOB '*[^0-9a-f]*'),
    request_count INTEGER NOT NULL DEFAULT 0,
    error_count INTEGER NOT NULL DEFAULT 0,
    bytes_sent INTEGER NOT NULL DEFAULT 0,
    request_length INTEGER NOT NULL DEFAULT 0,
    owned_request_count INTEGER NOT NULL DEFAULT 0,
    owned_error_count INTEGER NOT NULL DEFAULT 0,
    owned_bytes_sent INTEGER NOT NULL DEFAULT 0,
    owned_request_length INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(hour_sec,node_id,host,origin), CHECK (request_count BETWEEN 0 AND 9223372036854775807 AND error_count BETWEEN 0 AND 9223372036854775807 AND bytes_sent BETWEEN 0 AND 9223372036854775807 AND request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count BETWEEN 0 AND 9223372036854775807 AND owned_error_count BETWEEN 0 AND 9223372036854775807 AND owned_bytes_sent BETWEEN 0 AND 9223372036854775807 AND owned_request_length BETWEEN 0 AND 9223372036854775807 AND owned_request_count<=request_count AND owned_error_count<=error_count AND owned_bytes_sent<=bytes_sent AND owned_request_length<=request_length AND request_count>=error_count AND owned_request_count>=owned_error_count AND request_count-owned_request_count>=error_count-owned_error_count AND (request_count!=0 OR (bytes_sent=0 AND request_length=0)) AND (owned_request_count!=0 OR (owned_bytes_sent=0 AND owned_request_length=0)) AND (request_count!=owned_request_count OR (bytes_sent=owned_bytes_sent AND request_length=owned_request_length)) AND typeof(request_count)='integer' AND typeof(error_count)='integer' AND typeof(bytes_sent)='integer' AND typeof(request_length)='integer' AND typeof(owned_request_count)='integer' AND typeof(owned_error_count)='integer' AND typeof(owned_bytes_sent)='integer' AND typeof(owned_request_length)='integer')
);
-- +goose StatementBegin
CREATE TRIGGER of_accumulate_access_hours AFTER INSERT ON of_node_access_logs
WHEN NEW.rollup_input=1 AND EXISTS(SELECT 1 FROM of_access_hour_store WHERE slot=1)
AND (coalesce(unixepoch(substr(NEW.logged_at,1,19) || ltrim(substr(NEW.logged_at,20),'.0123456789')),9223372036854775807) / 3600 * 3600) > unixepoch('now')-7776000
BEGIN
    INSERT INTO of_access_log_hourly(node_id,hour,host,request_count, error_count, bytes_sent, request_length, owned_request_count, owned_error_count, owned_bytes_sent, owned_request_length)
    VALUES(NEW.node_id,(coalesce(unixepoch(substr(NEW.logged_at,1,19) || ltrim(substr(NEW.logged_at,20),'.0123456789')),9223372036854775807) / 3600 * 3600),NEW.host,1, CASE WHEN NEW.status_code>=500 THEN 1 ELSE 0 END, NEW.bytes_sent, NEW.request_length, 1, CASE WHEN NEW.status_code>=500 THEN 1 ELSE 0 END, NEW.bytes_sent, NEW.request_length)
    ON CONFLICT(node_id,hour,host) DO UPDATE SET request_count=request_count+excluded.request_count, error_count=error_count+excluded.error_count, bytes_sent=bytes_sent+excluded.bytes_sent, request_length=request_length+excluded.request_length, owned_request_count=owned_request_count+excluded.owned_request_count, owned_error_count=owned_error_count+excluded.owned_error_count, owned_bytes_sent=owned_bytes_sent+excluded.owned_bytes_sent, owned_request_length=owned_request_length+excluded.owned_request_length;
END;
-- +goose StatementEnd
CREATE VIEW of_access_hour_contributions AS
SELECT hour AS hour_sec,node_id,host,origin,request_count, error_count, bytes_sent, request_length, owned_request_count, owned_error_count, owned_bytes_sent, owned_request_length FROM of_access_log_hourly CROSS JOIN of_access_hour_store
UNION ALL SELECT hour_sec,node_id,host,origin,request_count, error_count, bytes_sent, request_length, owned_request_count, owned_error_count, owned_bytes_sent, owned_request_length FROM of_access_hour_carry;

-- +goose Down
CREATE TEMP TABLE access_hour_forward_only(v INTEGER CHECK(v=0));
INSERT INTO access_hour_forward_only VALUES(1);
