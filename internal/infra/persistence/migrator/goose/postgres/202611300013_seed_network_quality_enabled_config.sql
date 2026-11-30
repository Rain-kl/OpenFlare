-- +goose Up
INSERT INTO w_system_configs ("key", "value", "type", "visibility", "description", "created_at", "updated_at")
VALUES (
    'network_quality_enabled',
    'false',
    'business',
    1,
    '是否启用网络质量矩阵、情报数据集与 SmartDNS 延迟质量分析（关闭可显著降低主控内存占用）',
    CURRENT_TIMESTAMP,
    CURRENT_TIMESTAMP
)
ON CONFLICT ("key") DO NOTHING;

-- +goose Down
DELETE FROM w_system_configs WHERE "key" = 'network_quality_enabled';
