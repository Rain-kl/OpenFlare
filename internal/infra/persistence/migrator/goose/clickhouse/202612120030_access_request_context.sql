-- +goose Up
ALTER TABLE of_node_access_logs
    ADD COLUMN IF NOT EXISTS request_id String DEFAULT '',
    ADD COLUMN IF NOT EXISTS started_at_unix_us Int64 DEFAULT 0,
    ADD COLUMN IF NOT EXISTS peer_addr String DEFAULT '',
    ADD COLUMN IF NOT EXISTS client_ip_source String DEFAULT '',
    ADD CONSTRAINT IF NOT EXISTS valid_request_id CHECK request_id = '' OR (match(request_id, '^[0-9a-f]{32}$') AND request_id != '00000000000000000000000000000000'),
    ADD CONSTRAINT IF NOT EXISTS valid_request_start CHECK started_at_unix_us BETWEEN 0 AND 9223372036854775,
    ADD CONSTRAINT IF NOT EXISTS valid_request_source CHECK length(peer_addr) <= 45 AND ((client_ip_source = '' AND peer_addr = '') OR (client_ip_source IN ('peer','trusted_proxy') AND peer_addr != '')),
    ADD INDEX IF NOT EXISTS idx_node_access_request_id request_id TYPE bloom_filter(0.01) GRANULARITY 1;

-- +goose Down
ALTER TABLE of_node_access_logs
    DROP INDEX IF EXISTS idx_node_access_request_id,
    DROP CONSTRAINT IF EXISTS valid_request_source,
    DROP CONSTRAINT IF EXISTS valid_request_start,
    DROP CONSTRAINT IF EXISTS valid_request_id,
    DROP COLUMN IF EXISTS client_ip_source,
    DROP COLUMN IF EXISTS peer_addr,
    DROP COLUMN IF EXISTS started_at_unix_us,
    DROP COLUMN IF EXISTS request_id;
