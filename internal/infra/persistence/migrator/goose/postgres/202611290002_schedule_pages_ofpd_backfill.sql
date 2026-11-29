-- +goose Up
INSERT INTO w_schedules (name, task_type, cron, payload, is_active, hide_success_log, created_at, updated_at)
SELECT 'OpenFlare Pages 交付包回填', 'of_pages_ofpd_backfill', '* * * * *', '{}', TRUE, TRUE, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
WHERE NOT EXISTS (SELECT 1 FROM w_schedules WHERE task_type = 'of_pages_ofpd_backfill');

-- +goose Down
DELETE FROM w_schedules WHERE task_type = 'of_pages_ofpd_backfill' AND name = 'OpenFlare Pages 交付包回填';
