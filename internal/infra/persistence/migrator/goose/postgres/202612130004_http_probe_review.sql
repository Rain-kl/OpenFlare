-- +goose Up
ALTER TABLE of_ip_assessments ADD COLUMN http_checked INTEGER;
ALTER TABLE of_ip_assessments ADD COLUMN http_unknown INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_ip_assessments ADD COLUMN http_hits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_ip_assessments ADD COLUMN unattributed_hits INTEGER;
ALTER TABLE of_ip_assessments ADD COLUMN window_truncated BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE of_ip_assessments DROP COLUMN window_truncated;
ALTER TABLE of_ip_assessments DROP COLUMN unattributed_hits;
ALTER TABLE of_ip_assessments DROP COLUMN http_hits;
ALTER TABLE of_ip_assessments DROP COLUMN http_unknown;
ALTER TABLE of_ip_assessments DROP COLUMN http_checked;
