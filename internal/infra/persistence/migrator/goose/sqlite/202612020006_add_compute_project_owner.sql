-- +goose Up
ALTER TABLE of_compute_projects ADD COLUMN owner_user_id INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_of_compute_projects_owner ON of_compute_projects (owner_user_id);

-- +goose Down
DROP INDEX idx_of_compute_projects_owner;
ALTER TABLE of_compute_projects DROP COLUMN owner_user_id;
