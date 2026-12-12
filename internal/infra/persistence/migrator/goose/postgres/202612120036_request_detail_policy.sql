-- +goose Up
-- Reject a collision instead of silently activating a pre-existing custom key.
INSERT INTO w_system_configs (key, value, type, visibility, description, created_at, updated_at) VALUES
    ('request_detail_capture_enabled', 'false', 'business', 0, '保存安全命中请求的受限详情（默认关闭）', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
    ('request_detail_retention_days', '3', 'business', 0, '新请求详情保留天数（1 至 30 天）', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);

-- +goose Down
DELETE FROM w_system_configs WHERE key IN ('request_detail_capture_enabled', 'request_detail_retention_days');
