-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
    bad_project BIGINT;
BEGIN
    SELECT p.id INTO bad_project
    FROM of_compute_projects AS p
    WHERE p.active_deployment_id IS NOT NULL
      AND NOT EXISTS (
          SELECT 1 FROM of_compute_targets AS t
          WHERE t.project_id = p.id AND t.region_id = 0
      )
    LIMIT 1;
    IF bad_project IS NOT NULL THEN
        RAISE EXCEPTION 'compute project % has un-adopted active_deployment_id (ambiguous owner_user_id or missing package); assign owner_user_id or revoke before upgrading', bad_project;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE of_compute_projects
    DROP COLUMN pending_deployment_id,
    DROP COLUMN active_deployment_id,
    DROP COLUMN release_sequence;

DROP INDEX idx_of_compute_deployments_executor;
ALTER TABLE of_compute_deployments
    DROP COLUMN executor_node_id,
    DROP COLUMN placement,
    DROP COLUMN draining_until;

UPDATE of_compute_replicas SET region_id = 0 WHERE region_id IS NULL;
ALTER TABLE of_compute_replicas
    DROP COLUMN reserved_until,
    ALTER COLUMN region_id SET DEFAULT 0,
    ALTER COLUMN region_id SET NOT NULL;

-- +goose Down
ALTER TABLE of_compute_replicas
    ALTER COLUMN region_id DROP NOT NULL,
    ALTER COLUMN region_id DROP DEFAULT,
    ADD COLUMN reserved_until TIMESTAMPTZ;

ALTER TABLE of_compute_deployments
    ADD COLUMN executor_node_id BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN placement TEXT,
    ADD COLUMN draining_until TIMESTAMPTZ;
CREATE INDEX idx_of_compute_deployments_executor ON of_compute_deployments (executor_node_id, id);

ALTER TABLE of_compute_projects
    ADD COLUMN pending_deployment_id BIGINT,
    ADD COLUMN active_deployment_id BIGINT,
    ADD COLUMN release_sequence BIGINT NOT NULL DEFAULT 0;
