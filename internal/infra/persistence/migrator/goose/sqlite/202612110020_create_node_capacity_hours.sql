-- +goose Up
-- Historical rows keep their source IDs; only new no-ID wire events use (node, UTC millisecond).
ALTER TABLE of_node_metric_snapshots ADD COLUMN capacity_natural_identity INTEGER NOT NULL DEFAULT 0 CHECK (capacity_natural_identity IN (0,1));
-- Side-by-side: the existing ClickHouse extrema table is left untouched.
CREATE TABLE IF NOT EXISTS of_node_capacity_hours (
    node_id              TEXT NOT NULL,
    hour                 INTEGER NOT NULL,
    baseline             INTEGER NOT NULL DEFAULT 0 CHECK (baseline IN (0,1)),
    source_algorithm     TEXT NOT NULL,
    revision             INTEGER NOT NULL,
    cpu_usage_sum        REAL NOT NULL,
    cpu_usage_count      INTEGER NOT NULL,
    memory_usage_sum     REAL NOT NULL,
    memory_usage_count   INTEGER NOT NULL,
    network_rx_bytes     INTEGER NOT NULL,
    network_tx_bytes     INTEGER NOT NULL,
    disk_read_bytes      INTEGER NOT NULL,
    disk_write_bytes     INTEGER NOT NULL,
    network_rx_min       INTEGER,
    network_rx_max       INTEGER,
    network_tx_min       INTEGER,
    network_tx_max       INTEGER,
    disk_read_min        INTEGER,
    disk_read_max        INTEGER,
    disk_write_min       INTEGER,
    disk_write_max       INTEGER,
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
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_node_capacity_hours_hour ON of_node_capacity_hours (hour, node_id);

-- One durable cutoff even for nodes with no surviving samples or boundary counters.
CREATE TABLE IF NOT EXISTS of_node_capacity_retention (
    singleton INTEGER PRIMARY KEY CHECK(singleton=1),
    keep_from_hour INTEGER NOT NULL CHECK (keep_from_hour BETWEEN 0 AND 253402297200 AND keep_from_hour%3600=0)
) STRICT, WITHOUT ROWID;

-- Keep only capacity inputs after full raw metrics expire. Identical replay collapses;
-- divergent payloads for the same sample key must stay visible for fail-closed folding.
CREATE TABLE IF NOT EXISTS of_node_capacity_samples (
    node_id TEXT NOT NULL CHECK (node_id <> ''), sample_ms INTEGER NOT NULL CHECK (sample_ms BETWEEN 0 AND 253402300799999),
    sample_id INTEGER NOT NULL CHECK (sample_id >= 0), cpu REAL NOT NULL CHECK (cpu BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308),
    ram INTEGER NOT NULL, ram_total INTEGER NOT NULL, net_total_down INTEGER NOT NULL, net_total_up INTEGER NOT NULL,
    disk_read_bytes INTEGER NOT NULL, disk_write_bytes INTEGER NOT NULL,
    published_revision INTEGER NOT NULL DEFAULT 0 CHECK (published_revision>=0),
    PRIMARY KEY (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_node_capacity_samples_pending ON of_node_capacity_samples (node_id,sample_ms,sample_id) WHERE published_revision=0;
CREATE INDEX IF NOT EXISTS idx_node_capacity_samples_expiry ON of_node_capacity_samples (sample_ms);

-- SQLite rounds long fractions at its date parser. Parse the whole-second timestamp with its
-- original UTC offset, then add exactly the first three fractional digits without rounding.
CREATE VIEW IF NOT EXISTS of_node_capacity_raw_input_projection AS
SELECT node_id,
    unixepoch(substr(ts,1,19) || CASE
          WHEN substr(ts,-1) IN ('Z','z') THEN 'Z'
          WHEN substr(ts,-6,1) IN ('+','-') AND substr(ts,-3,1)=':' THEN substr(ts,-6)
          ELSE '' END) * 1000 +
        CASE WHEN substr(ts,20,1)!='.' THEN 0
             WHEN substr(ts,21,3) GLOB '[0-9][0-9][0-9]' THEN CAST(substr(ts,21,3) AS INTEGER)
             WHEN substr(ts,21,2) GLOB '[0-9][0-9]' THEN CAST(substr(ts,21,2) AS INTEGER)*10
             WHEN substr(ts,21,1) GLOB '[0-9]' THEN CAST(substr(ts,21,1) AS INTEGER)*100
             ELSE 0 END AS sample_ms,
    CASE WHEN capacity_natural_identity THEN 0 WHEN id=0 THEN -1 ELSE id END AS sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes, captured_at AS raw_time, id AS raw_id
FROM (SELECT *, CAST(captured_at AS TEXT) AS ts FROM of_node_metric_snapshots);

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS of_node_capacity_samples_insert AFTER INSERT ON of_node_metric_snapshots BEGIN
    INSERT INTO of_node_capacity_samples (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes)
    SELECT node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes FROM of_node_capacity_raw_input_projection WHERE raw_id=NEW.id AND node_id=NEW.node_id AND sample_ms >= 1000*(SELECT coalesce(max(keep_from_hour),0) FROM of_node_capacity_retention) ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd

-- Retention carry contains four cumulative endpoints only; never the expired sample identity, time, CPU or memory.
CREATE TABLE IF NOT EXISTS of_node_capacity_boundaries (
    node_id TEXT NOT NULL CHECK (node_id <> ''),
    boundary_hour INTEGER NOT NULL CHECK (boundary_hour BETWEEN 0 AND 253402297200 AND boundary_hour % 3600=0),
    net_total_down INTEGER NOT NULL, net_total_up INTEGER NOT NULL, disk_read_bytes INTEGER NOT NULL, disk_write_bytes INTEGER NOT NULL,
    PRIMARY KEY (node_id,boundary_hour,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes)
) STRICT, WITHOUT ROWID;

-- Operational control-plane metadata: the selected relational primary is shared by
-- all writers, including when the sole analytics data backend is ClickHouse.
CREATE TABLE IF NOT EXISTS of_control_capacity_publish_clock (
    singleton INTEGER PRIMARY KEY CHECK (singleton=1),
    revision INTEGER NOT NULL CHECK (revision>0)
) STRICT, WITHOUT ROWID;

-- +goose Down
-- Do not discard the raw identity marker while any live row depends on it.
CREATE TEMP TABLE capacity_down_guard (ready INTEGER NOT NULL CHECK (ready=1));
INSERT INTO capacity_down_guard SELECT 0 WHERE EXISTS (SELECT 1 FROM of_node_metric_snapshots WHERE capacity_natural_identity LIMIT 1);
DROP TABLE capacity_down_guard;
DROP TRIGGER IF EXISTS of_node_capacity_samples_insert;
DROP VIEW IF EXISTS of_node_capacity_raw_input_projection;
ALTER TABLE of_node_metric_snapshots DROP COLUMN capacity_natural_identity;
-- Keep independently retained history. Downgraded readers ignore this table.
SELECT 1;
