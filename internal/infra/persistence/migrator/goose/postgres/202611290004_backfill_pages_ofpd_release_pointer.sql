-- +goose Up
UPDATE of_pages_projects AS p
SET ofpd_deployment_id = COALESCE(
    (SELECT d.id FROM of_pages_deployments AS d
     WHERE d.project_id = p.id AND d.ofpd_upload_id <> 0 AND d.id = p.active_deployment_id),
    (SELECT d.id FROM of_pages_deployments AS d
     WHERE d.project_id = p.id AND d.ofpd_upload_id <> 0 AND d.ofpd_retain_until IS NOT NULL
     ORDER BY d.ofpd_retain_until DESC, d.id DESC LIMIT 1)
);
UPDATE of_pages_projects
SET ofpd_release_sequence = CASE
    WHEN ofpd_deployment_id = active_deployment_id THEN release_sequence
    WHEN release_sequence > 0 THEN release_sequence - 1
    ELSE 0 END
WHERE ofpd_deployment_id IS NOT NULL;

-- +goose Down
UPDATE of_pages_projects SET ofpd_deployment_id = NULL, ofpd_release_sequence = 0;
