-- +goose Up
ALTER TABLE of_waf_ip_groups ADD COLUMN builtin_key TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_of_waf_ip_groups_builtin_key ON of_waf_ip_groups (builtin_key) WHERE builtin_key <> '';

-- +goose Down
DROP INDEX idx_of_waf_ip_groups_builtin_key;
ALTER TABLE of_waf_ip_groups DROP COLUMN builtin_key;
