-- +goose Up
ALTER TABLE of_compute_deployments ADD COLUMN placement TEXT;

-- +goose Down
ALTER TABLE of_compute_deployments DROP COLUMN placement;
