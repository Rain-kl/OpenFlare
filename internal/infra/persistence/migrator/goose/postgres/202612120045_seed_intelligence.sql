-- +goose Up
INSERT INTO of_intelligence_progress (id) VALUES (1);
INSERT INTO w_system_configs (key, value, type, visibility, description, created_at, updated_at)
VALUES ('intelligence_engine_enabled', 'true', 'business', 0, '启用情报中心检测引擎和 IP 评分', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);

-- +goose Down
DELETE FROM w_system_configs WHERE key = 'intelligence_engine_enabled';
DELETE FROM of_intelligence_progress;
