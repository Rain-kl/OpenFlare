-- +goose Up
CREATE TABLE of_compute_replicas (
    deployment_id BIGINT NOT NULL,
    executor_node_id BIGINT NOT NULL,
    revision BIGINT NOT NULL,
    attempt BIGINT NOT NULL DEFAULT 0,
    report_sequence BIGINT NOT NULL DEFAULT 0,
    ready_until TIMESTAMPTZ,
    reserved_until TIMESTAMPTZ,
    PRIMARY KEY (deployment_id, executor_node_id)
);
CREATE INDEX idx_of_compute_replicas_executor ON of_compute_replicas (executor_node_id, deployment_id);

-- +goose Down
DROP TABLE of_compute_replicas;
