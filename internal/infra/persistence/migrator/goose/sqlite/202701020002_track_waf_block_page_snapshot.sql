-- +goose Up
DROP TRIGGER IF EXISTS dirty_edge_setting_insert;
DROP TRIGGER IF EXISTS dirty_edge_setting_update;
DROP TRIGGER IF EXISTS dirty_edge_setting_delete;

-- +goose StatementBegin
CREATE TRIGGER dirty_edge_setting_insert AFTER INSERT ON w_system_configs
WHEN NEW.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'waf_block_page_enabled', 'waf_block_page_html',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address')
BEGIN
    UPDATE of_edge_snapshot_state SET source_revision = source_revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER dirty_edge_setting_update AFTER UPDATE OF key, value ON w_system_configs
WHEN (NEW.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'waf_block_page_enabled', 'waf_block_page_html',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address') OR OLD.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'waf_block_page_enabled', 'waf_block_page_html',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address')) AND (NEW.key IS NOT OLD.key OR NEW.value IS NOT OLD.value)
BEGIN
    UPDATE of_edge_snapshot_state SET source_revision = source_revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER dirty_edge_setting_delete AFTER DELETE ON w_system_configs
WHEN OLD.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'waf_block_page_enabled', 'waf_block_page_html',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address')
BEGIN
    UPDATE of_edge_snapshot_state SET source_revision = source_revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS dirty_edge_setting_insert;
DROP TRIGGER IF EXISTS dirty_edge_setting_update;
DROP TRIGGER IF EXISTS dirty_edge_setting_delete;

-- +goose StatementBegin
CREATE TRIGGER dirty_edge_setting_insert AFTER INSERT ON w_system_configs
WHEN NEW.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address')
BEGIN
    UPDATE of_edge_snapshot_state SET source_revision = source_revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER dirty_edge_setting_update AFTER UPDATE OF key, value ON w_system_configs
WHEN (NEW.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address') OR OLD.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address')) AND (NEW.key IS NOT OLD.key OR NEW.value IS NOT OLD.value)
BEGIN
    UPDATE of_edge_snapshot_state SET source_revision = source_revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER dirty_edge_setting_delete AFTER DELETE ON w_system_configs
WHEN OLD.key IN ('edge_trusted_proxy_cidrs', 'edge_default_limit_conn_per_server', 'edge_default_limit_conn_per_ip',
    'edge_default_limit_rate', 'edge_default_limit_req_per_ip', 'origin_error_page_enabled',
    'origin_error_page_status_codes', 'origin_error_page_html', 'origin_error_page_get_only',
    'pow_page', 'site_auth_html', 'sw_offline_enabled', 'sw_offline_html', 'sw_offline_domains',
    'server_address')
BEGIN
    UPDATE of_edge_snapshot_state SET source_revision = source_revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd
