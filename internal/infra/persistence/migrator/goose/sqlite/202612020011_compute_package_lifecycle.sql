-- +goose Up
ALTER TABLE of_compute_deployments ADD COLUMN last_targeted_at DATETIME;

-- +goose Down
ALTER TABLE of_compute_deployments DROP COLUMN last_targeted_at;
