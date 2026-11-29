-- +goose Up
ALTER TABLE of_pages_deployments ADD COLUMN ofpd_upload_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_pages_deployments ADD COLUMN ofpd_build_after DATETIME;
ALTER TABLE of_pages_deployments ADD COLUMN ofpd_build_token TEXT NOT NULL DEFAULT '';
ALTER TABLE of_pages_deployments ADD COLUMN ofpd_retain_until DATETIME;
ALTER TABLE of_pages_projects ADD COLUMN release_sequence INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_of_pages_deployments_ofpd_upload_id ON of_pages_deployments (ofpd_upload_id);

-- +goose Down
DROP INDEX idx_of_pages_deployments_ofpd_upload_id;
ALTER TABLE of_pages_projects DROP COLUMN release_sequence;
ALTER TABLE of_pages_deployments DROP COLUMN ofpd_retain_until;
ALTER TABLE of_pages_deployments DROP COLUMN ofpd_build_token;
ALTER TABLE of_pages_deployments DROP COLUMN ofpd_build_after;
ALTER TABLE of_pages_deployments DROP COLUMN ofpd_upload_id;
