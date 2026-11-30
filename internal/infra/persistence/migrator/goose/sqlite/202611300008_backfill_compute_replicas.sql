-- +goose Up
INSERT INTO of_compute_replicas (deployment_id, executor_node_id, revision, attempt, report_sequence, ready_until)
SELECT r.deployment_id, d.executor_node_id, r.revision, r.attempt, r.report_sequence, r.ready_until
FROM of_compute_preparations AS r
JOIN of_compute_deployments AS d ON d.id = r.deployment_id
WHERE d.executor_node_id > 0;

-- +goose Down
DELETE FROM of_compute_preparations;
INSERT INTO of_compute_preparations (deployment_id, revision, attempt, report_sequence, ready_until)
SELECT r.deployment_id, r.revision, r.attempt, r.report_sequence, r.ready_until
FROM of_compute_replicas AS r
JOIN of_compute_deployments AS d ON d.id = r.deployment_id AND d.executor_node_id = r.executor_node_id;
