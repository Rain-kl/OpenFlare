-- +goose Up
UPDATE of_intelligence_progress
SET after_id = 0, through_id = 0, last_ip = '', started_us = 0, refreshed_us = 0, processed = 0, total = 0, replaying = FALSE
WHERE id = 1;

-- +goose Down
SELECT 1;
