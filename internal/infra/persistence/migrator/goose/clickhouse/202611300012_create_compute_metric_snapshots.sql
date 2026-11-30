-- +goose Up
CREATE TABLE IF NOT EXISTS of_compute_metric_snapshots (
    id UInt64,
    project_id UInt64,
    node_id String,
    captured_at DateTime64(3, 'UTC'),
    deployment_id UInt64,
    executions UInt64,
    failures UInt64,
    cancelled UInt64,
    cpu_micros UInt64,
    elapsed_micros UInt64
)
ENGINE = MergeTree()
PARTITION BY toYYYYMM(captured_at)
ORDER BY (project_id, captured_at, deployment_id, node_id, id)
TTL toDateTime(captured_at) + INTERVAL 30 DAY;

-- +goose Down
DROP TABLE IF EXISTS of_compute_metric_snapshots;
