-- +goose Up
CREATE TABLE of_compute_metric_snapshots (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL,
    node_id TEXT NOT NULL,
    captured_at TIMESTAMPTZ NOT NULL,
    deployment_id BIGINT NOT NULL,
    executions BIGINT NOT NULL DEFAULT 0,
    failures BIGINT NOT NULL DEFAULT 0,
    cancelled BIGINT NOT NULL DEFAULT 0,
    cpu_micros BIGINT NOT NULL DEFAULT 0,
    elapsed_micros BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX idx_of_compute_metrics_project_time ON of_compute_metric_snapshots (project_id, captured_at);
CREATE INDEX idx_of_compute_metrics_time ON of_compute_metric_snapshots (captured_at);

-- +goose Down
DROP TABLE of_compute_metric_snapshots;
