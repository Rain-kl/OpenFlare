-- +goose Up
ALTER TABLE of_compute_deployments ADD COLUMN draining_until DATETIME;

-- +goose Down
ALTER TABLE of_compute_deployments DROP COLUMN draining_until;
