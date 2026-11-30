-- +goose Up
INSERT INTO w_system_configs (key, value, type, visibility, description)
VALUES ('ofc_policy', '{}', 'system', 0, 'OFC 节点互联与缓存共享策略（JSON）。')
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM w_system_configs WHERE key = 'ofc_policy';
