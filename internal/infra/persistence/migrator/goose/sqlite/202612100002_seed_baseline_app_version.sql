-- +goose Up
INSERT INTO w_app_versions (
    version, title, summary, notice_kind, notice_scope, require_consent,
    is_applied, applied_at, apply_error, is_confirmed, confirmed_by, confirmed_at,
    created_at, updated_at
) VALUES (
    '4.3.5',
    'OpenFlare v4.3.5',
    '',
    'upgrade',
    'admin',
    FALSE,
    TRUE,
    CURRENT_TIMESTAMP,
    '',
    TRUE,
    0,
    CURRENT_TIMESTAMP,
    CURRENT_TIMESTAMP,
    CURRENT_TIMESTAMP
) ON CONFLICT (version) DO NOTHING;

-- +goose Down
DELETE FROM w_app_versions WHERE version = '4.3.5';
