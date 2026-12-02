-- +goose Up
CREATE TEMP TABLE _compute_takeover_guard (ok INTEGER CHECK (ok = 1));
INSERT INTO _compute_takeover_guard
SELECT 0
FROM of_compute_projects AS p
WHERE p.active_deployment_id IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM of_compute_targets AS t
      WHERE t.project_id = p.id AND t.region_id = 0
  );
DROP TABLE _compute_takeover_guard;

ALTER TABLE of_compute_projects DROP COLUMN pending_deployment_id;
ALTER TABLE of_compute_projects DROP COLUMN active_deployment_id;
ALTER TABLE of_compute_projects DROP COLUMN release_sequence;

DROP INDEX idx_of_compute_deployments_executor;
ALTER TABLE of_compute_deployments DROP COLUMN executor_node_id;
ALTER TABLE of_compute_deployments DROP COLUMN placement;
ALTER TABLE of_compute_deployments DROP COLUMN draining_until;

CREATE TABLE of_compute_replicas_new (
    deployment_id BIGINT NOT NULL,
    executor_node_id BIGINT NOT NULL,
    region_id BIGINT NOT NULL DEFAULT 0,
    revision BIGINT NOT NULL,
    attempt BIGINT NOT NULL DEFAULT 0,
    report_sequence BIGINT NOT NULL DEFAULT 0,
    ready_until DATETIME,
    serving BOOLEAN NOT NULL DEFAULT FALSE,
    retire_at DATETIME,
    PRIMARY KEY (deployment_id, executor_node_id)
);
INSERT INTO of_compute_replicas_new (
    deployment_id, executor_node_id, region_id, revision, attempt, report_sequence, ready_until, serving, retire_at
)
SELECT
    deployment_id, executor_node_id, COALESCE(region_id, 0), revision, attempt, report_sequence, ready_until, serving, retire_at
FROM of_compute_replicas;
DROP TABLE of_compute_replicas;
ALTER TABLE of_compute_replicas_new RENAME TO of_compute_replicas;
CREATE INDEX idx_of_compute_replicas_executor ON of_compute_replicas (executor_node_id, deployment_id);

-- +goose Down
CREATE TABLE of_compute_replicas_old (
    deployment_id BIGINT NOT NULL,
    executor_node_id BIGINT NOT NULL,
    revision BIGINT NOT NULL,
    attempt BIGINT NOT NULL DEFAULT 0,
    report_sequence BIGINT NOT NULL DEFAULT 0,
    ready_until DATETIME,
    reserved_until DATETIME,
    region_id BIGINT,
    serving BOOLEAN NOT NULL DEFAULT FALSE,
    retire_at DATETIME,
    PRIMARY KEY (deployment_id, executor_node_id)
);
INSERT INTO of_compute_replicas_old (
    deployment_id, executor_node_id, revision, attempt, report_sequence, ready_until, region_id, serving, retire_at
)
SELECT
    deployment_id, executor_node_id, revision, attempt, report_sequence, ready_until, region_id, serving, retire_at
FROM of_compute_replicas;
DROP TABLE of_compute_replicas;
ALTER TABLE of_compute_replicas_old RENAME TO of_compute_replicas;
CREATE INDEX idx_of_compute_replicas_executor ON of_compute_replicas (executor_node_id, deployment_id);

ALTER TABLE of_compute_deployments ADD COLUMN draining_until DATETIME;
ALTER TABLE of_compute_deployments ADD COLUMN placement TEXT;
ALTER TABLE of_compute_deployments ADD COLUMN executor_node_id BIGINT NOT NULL DEFAULT 0;
CREATE INDEX idx_of_compute_deployments_executor ON of_compute_deployments (executor_node_id, id);

ALTER TABLE of_compute_projects ADD COLUMN release_sequence BIGINT NOT NULL DEFAULT 0;
ALTER TABLE of_compute_projects ADD COLUMN active_deployment_id BIGINT;
ALTER TABLE of_compute_projects ADD COLUMN pending_deployment_id BIGINT;
