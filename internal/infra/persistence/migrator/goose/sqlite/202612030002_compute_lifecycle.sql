-- +goose Up
ALTER TABLE of_compute_projects ADD COLUMN stopped BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE of_compute_projects ADD COLUMN runtime_generation INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_compute_projects DROP COLUMN runtime_generation;
ALTER TABLE of_compute_projects DROP COLUMN stopped;
