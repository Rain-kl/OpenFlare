-- +goose Up
INSERT INTO w_system_configs (key, value, type, visibility, description, created_at, updated_at)
VALUES
    ('waf_block_page_enabled', 'true', 'business', 0, '被 WAF 阻止时是否返回阻止页（关闭则仅返回状态码）', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
    ('waf_block_page_html', '', 'business', 0, 'WAF 阻止页自定义 HTML（空则使用内置默认）', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM w_system_configs WHERE key IN ('waf_block_page_enabled', 'waf_block_page_html');
