-- +goose Up
INSERT INTO w_schedules (name, task_type, cron, payload, is_active, hide_success_log, created_at, updated_at)
SELECT 'OpenFlare IP 分析与评分', 'of_intelligence_analysis', '* * * * *', '{}', 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
WHERE NOT EXISTS (SELECT 1 FROM w_schedules WHERE task_type = 'of_intelligence_analysis');

-- +goose Down
DELETE FROM w_schedules WHERE task_type = 'of_intelligence_analysis' AND name = 'OpenFlare IP 分析与评分';
