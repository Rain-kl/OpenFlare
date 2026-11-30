-- +goose Up
CREATE TABLE of_compute_projects (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name VARCHAR(128) NOT NULL,
    pending_deployment_id BIGINT,
    active_deployment_id BIGINT,
    intent_revision BIGINT NOT NULL DEFAULT 0,
    release_sequence BIGINT NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE TABLE of_compute_deployments (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id BIGINT NOT NULL,
    executor_node_id BIGINT NOT NULL,
    upload_id BIGINT NOT NULL,
    runtime VARCHAR(64) NOT NULL,
    package_sha256 VARCHAR(64) NOT NULL,
    package_size BIGINT NOT NULL,
    source VARCHAR(32) NOT NULL DEFAULT '',
    source_ref TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL
);
CREATE INDEX idx_of_compute_deployments_project ON of_compute_deployments (project_id, id);
CREATE INDEX idx_of_compute_deployments_executor ON of_compute_deployments (executor_node_id, id);
CREATE UNIQUE INDEX idx_of_compute_deployments_upload ON of_compute_deployments (upload_id);
CREATE TABLE of_compute_replicas (
    deployment_id BIGINT NOT NULL,
    executor_node_id BIGINT NOT NULL,
    revision BIGINT NOT NULL,
    attempt BIGINT NOT NULL DEFAULT 0,
    report_sequence BIGINT NOT NULL DEFAULT 0,
    ready_until DATETIME,
    reserved_until DATETIME,
    PRIMARY KEY (deployment_id, executor_node_id)
);
CREATE INDEX idx_of_compute_replicas_executor ON of_compute_replicas (executor_node_id, deployment_id);

-- +goose Down
DROP TABLE of_compute_replicas;
DROP TABLE of_compute_deployments;
DROP TABLE of_compute_projects;
