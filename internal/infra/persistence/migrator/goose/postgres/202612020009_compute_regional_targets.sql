-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN compute_region_id BIGINT NOT NULL DEFAULT 0;
CREATE TABLE of_compute_targets (
    project_id BIGINT NOT NULL,
    region_id BIGINT NOT NULL,
    deployment_id BIGINT NOT NULL,
    revision BIGINT NOT NULL,
    PRIMARY KEY (project_id, region_id)
);
CREATE INDEX idx_of_compute_targets_deployment ON of_compute_targets (deployment_id);
ALTER TABLE of_compute_replicas ADD COLUMN region_id BIGINT;
ALTER TABLE of_compute_replicas ADD COLUMN serving BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE of_compute_replicas ADD COLUMN retire_at TIMESTAMPTZ;

-- +goose Down
DELETE FROM of_compute_replicas WHERE region_id IS NOT NULL;
ALTER TABLE of_compute_replicas DROP COLUMN retire_at;
ALTER TABLE of_compute_replicas DROP COLUMN serving;
ALTER TABLE of_compute_replicas DROP COLUMN region_id;
DROP TABLE of_compute_targets;
ALTER TABLE of_proxy_routes DROP COLUMN compute_region_id;
