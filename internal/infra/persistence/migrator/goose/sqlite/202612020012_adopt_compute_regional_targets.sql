-- +goose Up
INSERT INTO of_compute_targets (project_id, region_id, deployment_id, revision)
SELECT
    p.id,
    0,
    p.active_deployment_id,
    CASE
        WHEN p.intent_revision >= p.release_sequence AND p.intent_revision > 0 THEN p.intent_revision
        WHEN p.release_sequence > 0 THEN p.release_sequence
        ELSE 1
    END
FROM of_compute_projects AS p
WHERE p.owner_user_id > 0
  AND p.active_deployment_id IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM of_compute_deployments AS d
      WHERE d.id = p.active_deployment_id AND d.project_id = p.id AND d.upload_id > 0
  )
  AND NOT EXISTS (
      SELECT 1 FROM of_compute_targets AS t
      WHERE t.project_id = p.id AND t.region_id = 0
  );

DROP TABLE IF EXISTS _compute_takeover_guard;
CREATE TEMP TABLE _compute_takeover_guard (compute_takeover_requires_owner_and_package INTEGER CHECK (compute_takeover_requires_owner_and_package = 1));
INSERT INTO _compute_takeover_guard
SELECT 0
FROM of_compute_projects AS p
WHERE p.active_deployment_id IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM of_compute_targets AS t
      WHERE t.project_id = p.id AND t.region_id = 0
  );
DROP TABLE _compute_takeover_guard;

UPDATE of_compute_projects
SET intent_revision = (
    SELECT t.revision FROM of_compute_targets AS t
    WHERE t.project_id = of_compute_projects.id AND t.region_id = 0
)
WHERE owner_user_id > 0
  AND active_deployment_id IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM of_compute_targets AS t
      WHERE t.project_id = of_compute_projects.id AND t.region_id = 0 AND t.revision > of_compute_projects.intent_revision
  );

UPDATE of_compute_deployments
SET last_targeted_at = COALESCE(last_targeted_at, draining_until, CURRENT_TIMESTAMP)
WHERE last_targeted_at IS NULL
  AND (
      EXISTS (SELECT 1 FROM of_compute_targets AS t WHERE t.deployment_id = of_compute_deployments.id)
      OR draining_until IS NOT NULL
  );

UPDATE of_compute_replicas
SET region_id = 0,
    serving = TRUE,
    revision = CASE WHEN revision > 0 THEN revision ELSE 1 END,
    retire_at = NULL
WHERE region_id IS NULL
  AND EXISTS (
      SELECT 1
      FROM of_compute_deployments AS d
      JOIN of_compute_projects AS p ON p.id = d.project_id
      JOIN of_compute_targets AS t ON t.project_id = p.id AND t.region_id = 0 AND t.deployment_id = d.id
      JOIN of_nodes AS n ON n.id = of_compute_replicas.executor_node_id AND n.owner_user_id = p.owner_user_id
      WHERE d.id = of_compute_replicas.deployment_id
        AND p.owner_user_id > 0
        AND p.active_deployment_id = d.id
  );

UPDATE of_compute_replicas
SET region_id = 0,
    serving = FALSE,
    revision = CASE WHEN revision > 0 THEN revision ELSE 1 END,
    retire_at = (SELECT d.draining_until FROM of_compute_deployments AS d WHERE d.id = of_compute_replicas.deployment_id)
WHERE region_id IS NULL
  AND ready_until IS NOT NULL
  AND EXISTS (
      SELECT 1
      FROM of_compute_deployments AS d
      JOIN of_compute_projects AS p ON p.id = d.project_id
      WHERE d.id = of_compute_replicas.deployment_id
        AND d.draining_until IS NOT NULL
        AND (p.active_deployment_id IS NULL OR p.active_deployment_id <> d.id)
  );

DELETE FROM of_compute_replicas WHERE region_id IS NULL;

-- +goose Down
UPDATE of_compute_projects
SET active_deployment_id = (
        SELECT t.deployment_id FROM of_compute_targets AS t
        WHERE t.project_id = of_compute_projects.id AND t.region_id = 0
    ),
    release_sequence = COALESCE((
        SELECT t.revision FROM of_compute_targets AS t
        WHERE t.project_id = of_compute_projects.id AND t.region_id = 0
    ), release_sequence)
WHERE active_deployment_id IS NULL
  AND EXISTS (
      SELECT 1 FROM of_compute_targets AS t
      WHERE t.project_id = of_compute_projects.id AND t.region_id = 0
  );
