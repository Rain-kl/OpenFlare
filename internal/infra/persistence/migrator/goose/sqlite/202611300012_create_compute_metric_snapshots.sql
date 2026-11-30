-- +goose Up
CREATE TABLE of_compute_metric_snapshots (
    id INTEGER PRIMARY KEY,
    project_id INTEGER NOT NULL,
    node_id TEXT NOT NULL,
    captured_at DATETIME NOT NULL,
    deployment_id INTEGER NOT NULL,
    executions INTEGER NOT NULL DEFAULT 0,
    failures INTEGER NOT NULL DEFAULT 0,
    cancelled INTEGER NOT NULL DEFAULT 0,
    cpu_micros INTEGER NOT NULL DEFAULT 0,
    elapsed_micros INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_of_compute_metrics_project_time ON of_compute_metric_snapshots (project_id, captured_at);
CREATE INDEX idx_of_compute_metrics_time ON of_compute_metric_snapshots (captured_at);

-- +goose Down
DROP TABLE of_compute_metric_snapshots;
