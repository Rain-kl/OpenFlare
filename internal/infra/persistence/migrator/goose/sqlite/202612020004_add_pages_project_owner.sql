-- +goose Up
ALTER TABLE of_pages_projects ADD COLUMN owner_user_id INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_of_pages_projects_owner ON of_pages_projects (owner_user_id);

-- +goose Down
DROP INDEX idx_of_pages_projects_owner;
ALTER TABLE of_pages_projects DROP COLUMN owner_user_id;
