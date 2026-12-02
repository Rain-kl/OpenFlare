-- +goose Up
ALTER TABLE of_compute_deployments ADD COLUMN draining_until TIMESTAMPTZ;

-- +goose Down
ALTER TABLE of_compute_deployments DROP COLUMN draining_until;
