-- +goose Up
INSERT INTO w_system_configs (key, value, type, visibility, description, created_at, updated_at)
VALUES ('push_inbox_forwarding_policy', '{"enabled":false,"routes":[]}', 'system', 0, '站内信分级转发规则配置（JSON）', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM w_system_configs WHERE key = 'push_inbox_forwarding_policy';
