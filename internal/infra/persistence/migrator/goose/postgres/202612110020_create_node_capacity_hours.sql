-- +goose Up
-- Historical rows keep their source IDs; only new no-ID wire events use (node, UTC millisecond).
ALTER TABLE of_node_metric_snapshots ADD COLUMN IF NOT EXISTS capacity_natural_identity BOOLEAN NOT NULL DEFAULT FALSE;
-- Side-by-side: the existing ClickHouse extrema table is left untouched.
CREATE TABLE IF NOT EXISTS of_node_capacity_hours (
    node_id              TEXT COLLATE "C" NOT NULL,
    hour                 BIGINT NOT NULL,
    baseline             BOOLEAN NOT NULL DEFAULT FALSE,
    source_algorithm     TEXT NOT NULL,
    revision             BIGINT NOT NULL,
    cpu_usage_sum        DOUBLE PRECISION NOT NULL,
    cpu_usage_count      BIGINT NOT NULL,
    memory_usage_sum     DOUBLE PRECISION NOT NULL,
    memory_usage_count   BIGINT NOT NULL,
    network_rx_bytes     BIGINT NOT NULL,
    network_tx_bytes     BIGINT NOT NULL,
    disk_read_bytes      BIGINT NOT NULL,
    disk_write_bytes     BIGINT NOT NULL,
    network_rx_min       BIGINT,
    network_rx_max       BIGINT,
    network_tx_min       BIGINT,
    network_tx_max       BIGINT,
    disk_read_min        BIGINT,
    disk_read_max        BIGINT,
    disk_write_min       BIGINT,
    disk_write_max       BIGINT,
    CONSTRAINT valid_node CHECK (node_id <> ''),
    CONSTRAINT valid_hour CHECK (hour BETWEEN 0 AND 253402297200 AND hour % 3600 = 0),
    CONSTRAINT valid_source CHECK (source_algorithm IN ('adjacent-v1', 'ch-extrema-v1')),
    CONSTRAINT valid_extrema CHECK (
        (source_algorithm = 'adjacent-v1' AND network_rx_min IS NULL AND network_rx_max IS NULL AND network_tx_min IS NULL AND network_tx_max IS NULL AND disk_read_min IS NULL AND disk_read_max IS NULL AND disk_write_min IS NULL AND disk_write_max IS NULL) OR
        (source_algorithm = 'ch-extrema-v1' AND network_rx_min IS NOT NULL AND network_rx_max IS NOT NULL AND network_tx_min IS NOT NULL AND network_tx_max IS NOT NULL AND disk_read_min IS NOT NULL AND disk_read_max IS NOT NULL AND disk_write_min IS NOT NULL AND disk_write_max IS NOT NULL AND network_rx_min <= network_rx_max AND network_tx_min <= network_tx_max AND disk_read_min <= disk_read_max AND disk_write_min <= disk_write_max)
    ),
    CONSTRAINT positive_revision CHECK (revision > 0),
    CONSTRAINT valid_cpu CHECK (cpu_usage_sum BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308 AND cpu_usage_count > 0),
    CONSTRAINT valid_memory CHECK (memory_usage_sum BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308 AND memory_usage_count BETWEEN 0 AND cpu_usage_count AND (memory_usage_count > 0 OR memory_usage_sum = 0)),
    CONSTRAINT valid_counters CHECK (network_rx_bytes >= 0 AND network_tx_bytes >= 0 AND disk_read_bytes >= 0 AND disk_write_bytes >= 0),
    PRIMARY KEY (node_id, hour, baseline)
) PARTITION BY RANGE (hour);
CREATE TABLE IF NOT EXISTS of_node_capacity_hours_default PARTITION OF of_node_capacity_hours DEFAULT;
CREATE INDEX IF NOT EXISTS idx_node_capacity_hours_hour ON of_node_capacity_hours (hour, node_id);

-- One durable cutoff even for nodes with no surviving samples or boundary counters.
CREATE TABLE IF NOT EXISTS of_node_capacity_retention (
    singleton BIGINT PRIMARY KEY CHECK(singleton=1),
    keep_from_hour BIGINT NOT NULL CHECK (keep_from_hour BETWEEN 0 AND 253402297200 AND keep_from_hour%3600=0)
);

-- Keep only capacity inputs after full raw metrics expire. Identical replay collapses;
-- divergent payloads for the same sample key must stay visible for fail-closed folding.
CREATE TABLE IF NOT EXISTS of_node_capacity_samples (
    node_id TEXT COLLATE "C" NOT NULL CHECK (node_id <> ''), sample_ms BIGINT NOT NULL CHECK (sample_ms BETWEEN 0 AND 253402300799999),
    sample_id BIGINT NOT NULL CHECK (sample_id >= 0), cpu DOUBLE PRECISION NOT NULL CHECK (cpu BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308),
    ram BIGINT NOT NULL, ram_total BIGINT NOT NULL, net_total_down BIGINT NOT NULL, net_total_up BIGINT NOT NULL,
    disk_read_bytes BIGINT NOT NULL, disk_write_bytes BIGINT NOT NULL,
    published_revision BIGINT NOT NULL DEFAULT 0 CHECK (published_revision>=0),
    PRIMARY KEY (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes)
) PARTITION BY RANGE (sample_ms);
CREATE TABLE IF NOT EXISTS of_node_capacity_samples_default PARTITION OF of_node_capacity_samples DEFAULT;
CREATE INDEX IF NOT EXISTS idx_node_capacity_samples_pending ON of_node_capacity_samples (node_id,sample_ms,sample_id) WHERE published_revision=0;
CREATE INDEX IF NOT EXISTS idx_node_capacity_samples_expiry ON of_node_capacity_samples (sample_ms);

CREATE OR REPLACE VIEW of_node_capacity_raw_input_projection AS
SELECT node_id, floor(extract(epoch FROM captured_at)*1000)::bigint AS sample_ms, CASE WHEN capacity_natural_identity THEN 0 WHEN id=0 THEN -1 ELSE id END AS sample_id,
       cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes, captured_at AS raw_time
FROM of_node_metric_snapshots;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION of_project_node_capacity_samples() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO of_node_capacity_samples (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes)
    SELECT node_id, floor(extract(epoch FROM captured_at)*1000)::bigint, CASE WHEN capacity_natural_identity THEN 0 WHEN id=0 THEN -1 ELSE id END, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes
    FROM new_samples WHERE floor(extract(epoch FROM captured_at)*1000)::bigint >= 1000*(SELECT coalesce(max(keep_from_hour),0) FROM of_node_capacity_retention) ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER of_node_capacity_samples_insert AFTER INSERT ON of_node_metric_snapshots
REFERENCING NEW TABLE AS new_samples FOR EACH STATEMENT EXECUTE FUNCTION of_project_node_capacity_samples();

-- Retention carry contains four cumulative endpoints only; never the expired sample identity, time, CPU or memory.
CREATE TABLE IF NOT EXISTS of_node_capacity_boundaries (
    node_id TEXT COLLATE "C" NOT NULL CHECK (node_id <> ''),
    boundary_hour BIGINT NOT NULL CHECK (boundary_hour BETWEEN 0 AND 253402297200 AND boundary_hour % 3600=0),
    net_total_down BIGINT NOT NULL, net_total_up BIGINT NOT NULL, disk_read_bytes BIGINT NOT NULL, disk_write_bytes BIGINT NOT NULL,
    PRIMARY KEY (node_id,boundary_hour,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes)
);

-- Operational control-plane metadata: the selected relational primary is shared by
-- all writers, including when the sole analytics data backend is ClickHouse.
CREATE TABLE IF NOT EXISTS of_control_capacity_publish_clock (
    singleton BIGINT PRIMARY KEY CHECK (singleton=1),
    revision BIGINT NOT NULL CHECK (revision>0)
);

-- +goose Down
-- Do not discard the raw identity marker while any live row depends on it.
CREATE TEMP TABLE capacity_down_guard (ready INTEGER NOT NULL CHECK (ready=1));
INSERT INTO capacity_down_guard SELECT 0 WHERE EXISTS (SELECT 1 FROM of_node_metric_snapshots WHERE capacity_natural_identity LIMIT 1);
DROP TABLE capacity_down_guard;
DROP TRIGGER IF EXISTS of_node_capacity_samples_insert ON of_node_metric_snapshots;
DROP FUNCTION IF EXISTS of_project_node_capacity_samples();
DROP VIEW IF EXISTS of_node_capacity_raw_input_projection;
ALTER TABLE of_node_metric_snapshots DROP COLUMN capacity_natural_identity;
-- Keep independently retained history. Downgraded readers ignore this table.
SELECT 1;
