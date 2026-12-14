-- +goose Up
ALTER TABLE of_intelligence_progress ADD COLUMN paused BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE of_intelligence_progress ADD COLUMN elapsed_us BIGINT NOT NULL DEFAULT 0;
ALTER TABLE of_intelligence_progress ADD COLUMN lease_token TEXT NOT NULL DEFAULT '';
ALTER TABLE of_intelligence_progress ADD COLUMN lease_until_us BIGINT NOT NULL DEFAULT 0;
ALTER TABLE of_intelligence_progress ADD COLUMN last_error TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE of_intelligence_progress DROP COLUMN last_error;
ALTER TABLE of_intelligence_progress DROP COLUMN lease_until_us;
ALTER TABLE of_intelligence_progress DROP COLUMN lease_token;
ALTER TABLE of_intelligence_progress DROP COLUMN elapsed_us;
ALTER TABLE of_intelligence_progress DROP COLUMN paused;
