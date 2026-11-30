-- +goose Up
INSERT INTO w_system_configs (key, value, type, visibility, description)
VALUES ('ofc_policy', '', 'system', 0, 'OFC 节点互联策略（JSON），控制 Pages 多跳、跨组连接、探测换边和代填。')
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM w_system_configs WHERE key = 'ofc_policy';
