-- +goose Up
SELECT setval(
    pg_get_serial_sequence('w_schedules', 'id'),
    GREATEST(
        1,
        COALESCE((SELECT MAX(id) FROM w_schedules), 0),
        COALESCE((
            SELECT sequences.last_value
            FROM pg_sequences AS sequences
            WHERE format('%I.%I', sequences.schemaname, sequences.sequencename)::regclass =
                  pg_get_serial_sequence('w_schedules', 'id')::regclass
        ), 0)
    ),
    TRUE
);

INSERT INTO w_schedules (name, task_type, cron, payload, is_active, hide_success_log, created_at, updated_at)
SELECT 'OpenFlare IP 分析与评分', 'of_intelligence_analysis', '* * * * *', '{}', TRUE, TRUE, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
WHERE NOT EXISTS (SELECT 1 FROM w_schedules WHERE task_type = 'of_intelligence_analysis');

-- +goose Down
DELETE FROM w_schedules WHERE task_type = 'of_intelligence_analysis' AND name = 'OpenFlare IP 分析与评分';
