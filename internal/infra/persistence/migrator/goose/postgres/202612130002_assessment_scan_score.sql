-- +goose Up
ALTER TABLE of_ip_assessments ADD COLUMN scan_score INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE of_ip_assessments DROP COLUMN scan_score;
