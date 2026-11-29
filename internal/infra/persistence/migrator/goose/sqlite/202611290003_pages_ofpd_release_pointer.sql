-- +goose Up
ALTER TABLE of_pages_projects ADD COLUMN ofpd_deployment_id INTEGER;
ALTER TABLE of_pages_projects ADD COLUMN ofpd_release_sequence INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_pages_projects DROP COLUMN ofpd_release_sequence;
ALTER TABLE of_pages_projects DROP COLUMN ofpd_deployment_id;
