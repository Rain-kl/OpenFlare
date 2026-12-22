-- +goose Up
-- OpenFlare v3.5.0 baseline schema (PostgreSQL).
-- Squashed from 202606050001_bridge_legacy.sql through 202608070002_add_sw_offline_domains.sql.

CREATE TABLE IF NOT EXISTS of_acme_accounts (
    id BIGINT NOT NULL,
    email VARCHAR(255) NOT NULL DEFAULT '',
    url VARCHAR(255) NOT NULL DEFAULT '',
    private_key TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_acme_accounts_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_apply_logs (
    id BIGINT NOT NULL,
    node_id VARCHAR(64) NOT NULL,
    version VARCHAR(32) NOT NULL,
    result VARCHAR(32) NOT NULL,
    message TEXT,
    checksum VARCHAR(64) NOT NULL DEFAULT '',
    main_config_checksum VARCHAR(64) NOT NULL DEFAULT '',
    route_config_checksum VARCHAR(64) NOT NULL DEFAULT '',
    support_file_count INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT of_apply_logs_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_cf_connections (
    id BIGINT NOT NULL,
    source VARCHAR(32) NOT NULL DEFAULT '',
    dns_account_id BIGINT,
    "authorization" TEXT NOT NULL DEFAULT '',
    status VARCHAR(16) NOT NULL DEFAULT '',
    verified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_cf_connections_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_cf_pointing_groups (
    id BIGINT NOT NULL,
    name VARCHAR(128) NOT NULL,
    primary_node_id BIGINT NOT NULL,
    backup_node_id BIGINT,
    active_node_id BIGINT NOT NULL,
    default_proxied BOOLEAN NOT NULL DEFAULT FALSE,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_cf_pointing_groups_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_cf_pointing_members (
    id BIGINT NOT NULL,
    group_id BIGINT NOT NULL,
    zone_domain_id BIGINT NOT NULL,
    proxied BOOLEAN NOT NULL DEFAULT FALSE,
    cf_zone_id VARCHAR(64) NOT NULL DEFAULT '',
    cf_record_id VARCHAR(64) NOT NULL DEFAULT '',
    desired_ip VARCHAR(64) NOT NULL DEFAULT '',
    sync_status VARCHAR(16) NOT NULL DEFAULT 'pending',
    last_error TEXT NOT NULL DEFAULT '',
    synced_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_cf_pointing_members_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_config_versions (
    version VARCHAR(32) NOT NULL,
    snapshot_json TEXT NOT NULL,
    main_config TEXT NOT NULL DEFAULT '',
    rendered_config TEXT NOT NULL,
    support_files_json TEXT NOT NULL DEFAULT '[]',
    checksum VARCHAR(64) NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT FALSE,
    created_by VARCHAR(64) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_config_versions_pkey PRIMARY KEY (version)
);

CREATE TABLE IF NOT EXISTS of_dns_accounts (
    id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    type VARCHAR(64) NOT NULL,
    "authorization" TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_dns_accounts_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_node_health_events (
    id BIGINT NOT NULL,
    node_id VARCHAR(64) NOT NULL,
    event_type VARCHAR(64) NOT NULL,
    severity VARCHAR(16) NOT NULL,
    status VARCHAR(16) NOT NULL,
    message TEXT,
    first_triggered_at TIMESTAMPTZ NOT NULL,
    last_triggered_at TIMESTAMPTZ NOT NULL,
    reported_at TIMESTAMPTZ NOT NULL,
    resolved_at TIMESTAMPTZ,
    metadata_json TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_node_health_events_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_node_system_profiles (
    id BIGINT NOT NULL,
    node_id VARCHAR(64) NOT NULL,
    hostname VARCHAR(255) NOT NULL DEFAULT '',
    os_name VARCHAR(128) NOT NULL DEFAULT '',
    os_version VARCHAR(128) NOT NULL DEFAULT '',
    kernel_version VARCHAR(128) NOT NULL DEFAULT '',
    architecture VARCHAR(64) NOT NULL DEFAULT '',
    cpu_model VARCHAR(255) NOT NULL DEFAULT '',
    cpu_cores INTEGER NOT NULL DEFAULT 0,
    total_memory_bytes BIGINT NOT NULL DEFAULT 0,
    total_disk_bytes BIGINT NOT NULL DEFAULT 0,
    uptime_seconds BIGINT NOT NULL DEFAULT 0,
    reported_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_node_system_profiles_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_nodes (
    id BIGINT NOT NULL,
    node_id VARCHAR(64) NOT NULL,
    name VARCHAR(128) NOT NULL,
    ip VARCHAR(64) NOT NULL DEFAULT '',
    ip_manual_override BOOLEAN NOT NULL DEFAULT FALSE,
    geo_name VARCHAR(128) NOT NULL DEFAULT '',
    geo_latitude DOUBLE PRECISION,
    geo_longitude DOUBLE PRECISION,
    geo_manual_override BOOLEAN NOT NULL DEFAULT FALSE,
    access_token VARCHAR(128) NOT NULL DEFAULT '',
    auto_update_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    update_requested BOOLEAN NOT NULL DEFAULT FALSE,
    update_channel VARCHAR(16) NOT NULL DEFAULT 'stable',
    update_tag VARCHAR(64) NOT NULL DEFAULT '',
    restart_openresty_requested BOOLEAN NOT NULL DEFAULT FALSE,
    version VARCHAR(64) NOT NULL DEFAULT '',
    ext_version VARCHAR(64) NOT NULL DEFAULT '',
    openresty_status VARCHAR(16) NOT NULL DEFAULT 'unknown',
    openresty_message TEXT,
    status VARCHAR(16) NOT NULL DEFAULT 'offline',
    current_version VARCHAR(32) NOT NULL DEFAULT '',
    last_seen_at TIMESTAMPTZ,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    node_type VARCHAR(32) NOT NULL DEFAULT 'edge_node',
    relay_bind_port INTEGER NOT NULL DEFAULT 0,
    relay_vhost_http_port INTEGER NOT NULL DEFAULT 0,
    relay_auth_token VARCHAR(128) NOT NULL DEFAULT '',
    relay_agent_access_addr VARCHAR(255) NOT NULL DEFAULT '',
    relay_client_access_addr VARCHAR(255) NOT NULL DEFAULT '',
    relay_client_proxy_url VARCHAR(512) NOT NULL DEFAULT '',
    capabilities_json TEXT NOT NULL DEFAULT '[]',
    relay_status VARCHAR(16) NOT NULL DEFAULT 'unknown',
    relay_web_server_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT of_nodes_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_origins (
    id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    address VARCHAR(255) NOT NULL,
    remark VARCHAR(255) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_origins_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_pages_deployment_files (
    id BIGINT NOT NULL,
    deployment_id BIGINT NOT NULL,
    path VARCHAR(2048) NOT NULL,
    size BIGINT NOT NULL DEFAULT 0,
    checksum VARCHAR(64) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_pages_deployment_files_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_pages_deployments (
    id BIGINT NOT NULL,
    project_id BIGINT NOT NULL,
    deployment_number INTEGER NOT NULL,
    checksum VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'uploaded',
    artifact_path VARCHAR(2048) NOT NULL DEFAULT '',
    file_count INTEGER NOT NULL DEFAULT 0,
    total_size BIGINT NOT NULL DEFAULT 0,
    created_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    activated_at TIMESTAMPTZ,
    upload_id BIGINT NOT NULL DEFAULT 0,
    source_type VARCHAR(32) NOT NULL DEFAULT '',
    source_identity CHAR(64),
    source_revision CHAR(64),
    source_label VARCHAR(255) NOT NULL DEFAULT '',
    source_meta TEXT NOT NULL DEFAULT '',
    trigger_type VARCHAR(32) NOT NULL DEFAULT '',
    CONSTRAINT of_pages_deployments_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_pages_project_source_runtime (
    source_id BIGINT NOT NULL,
    etag VARCHAR(512) NOT NULL DEFAULT '',
    last_seen_revision CHAR(64) NOT NULL DEFAULT '',
    last_seen_detail TEXT NOT NULL DEFAULT '',
    last_applied_revision CHAR(64) NOT NULL DEFAULT '',
    last_applied_detail TEXT NOT NULL DEFAULT '',
    sync_status VARCHAR(32) NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    last_checked_at TIMESTAMPTZ,
    last_synced_at TIMESTAMPTZ,
    next_check_at TIMESTAMPTZ,
    lease_expires_at TIMESTAMPTZ,
    lease_token VARCHAR(64) NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_pages_project_source_runtime_pkey PRIMARY KEY (source_id)
);

CREATE TABLE IF NOT EXISTS of_pages_project_sources (
    id BIGINT NOT NULL,
    project_id BIGINT NOT NULL,
    source_type VARCHAR(32) NOT NULL DEFAULT '',
    remote_url TEXT NOT NULL DEFAULT '',
    allow_insecure BOOLEAN NOT NULL DEFAULT FALSE,
    github_repository VARCHAR(255) NOT NULL DEFAULT '',
    release_selector VARCHAR(16) NOT NULL DEFAULT '',
    release_tag VARCHAR(255) NOT NULL DEFAULT '',
    asset_name VARCHAR(255) NOT NULL DEFAULT '',
    auto_update_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    check_interval_minutes INTEGER NOT NULL DEFAULT 0,
    config_version INTEGER NOT NULL DEFAULT 0,
    source_identity CHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_pages_project_sources_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_pages_projects (
    id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    slug VARCHAR(128) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    spa_fallback_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    spa_fallback_path VARCHAR(512) NOT NULL DEFAULT '/index.html',
    api_proxy_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    api_proxy_path VARCHAR(255) NOT NULL DEFAULT '',
    api_proxy_pass VARCHAR(2048) NOT NULL DEFAULT '',
    api_proxy_rewrite VARCHAR(255) NOT NULL DEFAULT '',
    active_deployment_id BIGINT,
    root_dir VARCHAR(512) NOT NULL DEFAULT '',
    entry_file VARCHAR(512) NOT NULL DEFAULT 'index.html',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    content_config_version INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT of_pages_projects_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_proxy_routes (
    id BIGINT NOT NULL,
    site_name VARCHAR(255) NOT NULL DEFAULT '',
    origin_id BIGINT,
    origin_url VARCHAR(2048) NOT NULL,
    origin_host VARCHAR(255) NOT NULL DEFAULT '',
    upstreams TEXT NOT NULL DEFAULT '[]',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    enable_https BOOLEAN NOT NULL DEFAULT FALSE,
    redirect_http BOOLEAN NOT NULL DEFAULT FALSE,
    limit_conn_per_server INTEGER NOT NULL DEFAULT 0,
    limit_conn_per_ip INTEGER NOT NULL DEFAULT 0,
    limit_rate VARCHAR(32) NOT NULL DEFAULT '',
    cache_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    cache_policy VARCHAR(32) NOT NULL DEFAULT '',
    cache_rules TEXT NOT NULL DEFAULT '[]',
    custom_headers TEXT NOT NULL DEFAULT '[]',
    basic_auth_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    basic_auth_username VARCHAR(255) NOT NULL DEFAULT '',
    basic_auth_password VARCHAR(255) NOT NULL DEFAULT '',
    upstream_type VARCHAR(32) NOT NULL DEFAULT 'direct',
    tunnel_node_id BIGINT,
    tunnel_target_addr VARCHAR(512) NOT NULL DEFAULT '',
    tunnel_target_protocol VARCHAR(16) NOT NULL DEFAULT '',
    pages_project_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    limit_req_per_ip VARCHAR(32) NOT NULL DEFAULT '',
    CONSTRAINT of_proxy_routes_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_tls_certificates (
    id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    cert_pem TEXT NOT NULL,
    key_pem TEXT NOT NULL,
    not_before TIMESTAMPTZ,
    not_after TIMESTAMPTZ,
    remark VARCHAR(255) NOT NULL DEFAULT '',
    provider VARCHAR(64) NOT NULL DEFAULT 'upload',
    acme_account_id BIGINT NOT NULL DEFAULT 0,
    dns_account_id BIGINT NOT NULL DEFAULT 0,
    key_algorithm VARCHAR(32) NOT NULL DEFAULT '',
    auto_renew BOOLEAN NOT NULL DEFAULT FALSE,
    primary_domain VARCHAR(255) NOT NULL DEFAULT '',
    other_domains TEXT NOT NULL DEFAULT '',
    disable_cname BOOLEAN NOT NULL DEFAULT FALSE,
    skip_dns BOOLEAN NOT NULL DEFAULT FALSE,
    dns1 VARCHAR(128) NOT NULL DEFAULT '',
    dns2 VARCHAR(128) NOT NULL DEFAULT '',
    apply_status VARCHAR(64) NOT NULL DEFAULT 'ready',
    apply_message TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_tls_certificates_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_waf_ip_groups (
    id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    type VARCHAR(32) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    ip_list TEXT NOT NULL DEFAULT '[]',
    auto_config TEXT NOT NULL DEFAULT '{}',
    ext_ips TEXT NOT NULL DEFAULT '[]',
    subscription_url VARCHAR(2048) NOT NULL DEFAULT '',
    subscription_format VARCHAR(32) NOT NULL DEFAULT 'text',
    subscription_mapping_rule VARCHAR(255) NOT NULL DEFAULT '',
    sync_interval_minutes INTEGER NOT NULL DEFAULT 1440,
    last_synced_at TIMESTAMPTZ,
    next_sync_at TIMESTAMPTZ,
    last_sync_status VARCHAR(32) NOT NULL DEFAULT '',
    last_sync_message TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_waf_ip_groups_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_waf_rule_group_bindings (
    id BIGINT NOT NULL,
    rule_group_id BIGINT NOT NULL,
    proxy_route_id BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    sequence INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT of_waf_rule_group_bindings_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_waf_rule_groups (
    id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    is_global BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    graph TEXT NOT NULL DEFAULT '',
    revision BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT of_waf_rule_groups_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_zone_domains (
    id BIGINT NOT NULL,
    zone_id BIGINT NOT NULL,
    proxy_route_id BIGINT,
    domain VARCHAR(255) NOT NULL,
    cert_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_zone_domains_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS of_zones (
    id BIGINT NOT NULL,
    domain VARCHAR(255) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT of_zones_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS w_access_tokens (
    id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    name VARCHAR(128) NOT NULL,
    token_hash VARCHAR(64) NOT NULL,
    masked_token VARCHAR(64) NOT NULL,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    is_admin BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT access_tokens_pkey PRIMARY KEY (id),
    CONSTRAINT access_tokens_token_hash_key UNIQUE (token_hash)
);

CREATE TABLE IF NOT EXISTS w_auth_sources (
    id BIGINT NOT NULL,
    name VARCHAR(80) NOT NULL,
    type VARCHAR(20) NOT NULL,
    display_name VARCHAR(100),
    is_active BOOLEAN NOT NULL DEFAULT FALSE,
    client_id VARCHAR(255),
    client_secret VARCHAR(1024),
    openid_discovery_url VARCHAR(1024),
    scopes VARCHAR(255),
    icon_url VARCHAR(1024),
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT auth_sources_pkey PRIMARY KEY (id),
    CONSTRAINT auth_sources_name_key UNIQUE (name)
);

CREATE TABLE IF NOT EXISTS w_external_accounts (
    id BIGINT NOT NULL,
    auth_source_id BIGINT,
    user_id BIGINT NOT NULL,
    external_id VARCHAR(255) NOT NULL,
    external_username VARCHAR(255),
    email VARCHAR(255),
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT external_accounts_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS w_push_channels (
    id BIGINT NOT NULL,
    name VARCHAR(80) NOT NULL,
    description VARCHAR(255),
    type VARCHAR(50) NOT NULL DEFAULT 'custom',
    token VARCHAR(100),
    url TEXT NOT NULL,
    other TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT w_push_channels_pkey PRIMARY KEY (id),
    CONSTRAINT w_push_channels_name_key UNIQUE (name)
);

CREATE TABLE IF NOT EXISTS w_push_events (
    id BIGINT NOT NULL,
    event_key VARCHAR(80) NOT NULL,
    name VARCHAR(100) NOT NULL,
    channels TEXT NOT NULL,
    targets TEXT NOT NULL,
    template TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    task_type VARCHAR(100) NOT NULL DEFAULT '',
    CONSTRAINT w_push_events_pkey PRIMARY KEY (id),
    CONSTRAINT w_push_events_event_key_key UNIQUE (event_key)
);

CREATE TABLE IF NOT EXISTS w_push_histories (
    id BIGINT NOT NULL,
    event_key VARCHAR(80) NOT NULL,
    channel VARCHAR(50) NOT NULL,
    target VARCHAR(255) NOT NULL,
    title VARCHAR(255) NOT NULL,
    content TEXT NOT NULL,
    level VARCHAR(20) NOT NULL,
    status VARCHAR(20) NOT NULL,
    error_msg TEXT,
    created_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT w_push_histories_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS w_schedules (
    id BIGINT NOT NULL,
    name VARCHAR(128) NOT NULL,
    task_type VARCHAR(64) NOT NULL,
    cron VARCHAR(64) NOT NULL,
    payload TEXT,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT schedules_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS w_system_configs (
    key VARCHAR(64) NOT NULL,
    value TEXT NOT NULL,
    type VARCHAR(32) NOT NULL DEFAULT 'system',
    visibility INTEGER NOT NULL DEFAULT 0,
    description VARCHAR(255),
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT system_configs_pkey PRIMARY KEY (key)
);

CREATE TABLE IF NOT EXISTS w_task_executions (
    id BIGINT NOT NULL,
    task_id VARCHAR(128) NOT NULL,
    task_type VARCHAR(64) NOT NULL,
    task_name VARCHAR(128),
    status VARCHAR(32) NOT NULL,
    retryable BOOLEAN NOT NULL DEFAULT FALSE,
    max_retry INTEGER NOT NULL DEFAULT 0,
    retry_count INTEGER NOT NULL DEFAULT 0,
    log TEXT,
    error_message TEXT,
    result TEXT,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    duration BIGINT,
    payload TEXT,
    triggered_by VARCHAR(32) NOT NULL DEFAULT 'system',
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT task_executions_pkey PRIMARY KEY (id),
    CONSTRAINT task_executions_task_id_key UNIQUE (task_id)
);

CREATE TABLE IF NOT EXISTS w_templates (
    id BIGINT NOT NULL,
    key VARCHAR(80) NOT NULL,
    name VARCHAR(100) NOT NULL,
    type VARCHAR(20) NOT NULL DEFAULT 'email',
    subject VARCHAR(255),
    content TEXT NOT NULL,
    description VARCHAR(255),
    is_system BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT templates_pkey PRIMARY KEY (id),
    CONSTRAINT templates_key_key UNIQUE (key)
);

CREATE TABLE IF NOT EXISTS w_upload_stats (
    dimension VARCHAR(32) NOT NULL,
    stat_key VARCHAR(64) NOT NULL DEFAULT '',
    file_count BIGINT NOT NULL DEFAULT 0,
    file_size BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT w_upload_stats_pkey PRIMARY KEY (dimension, stat_key)
);

CREATE TABLE IF NOT EXISTS w_uploads (
    id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    file_name VARCHAR(255) NOT NULL,
    file_path VARCHAR(500) NOT NULL,
    file_size BIGINT NOT NULL,
    mime_type VARCHAR(100) NOT NULL,
    extension VARCHAR(50) NOT NULL,
    hash VARCHAR(64),
    type VARCHAR(50) NOT NULL,
    status VARCHAR(20) NOT NULL,
    metadata JSONB,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    access_mode INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT uploads_pkey PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS w_users (
    id BIGINT NOT NULL,
    username VARCHAR(64),
    password VARCHAR(255),
    nickname VARCHAR(255),
    email VARCHAR(255),
    avatar_url VARCHAR(255),
    is_active BOOLEAN DEFAULT TRUE,
    is_admin BOOLEAN DEFAULT FALSE,
    bio VARCHAR(500),
    phone VARCHAR(32),
    gender VARCHAR(16),
    website VARCHAR(255),
    location VARCHAR(255),
    last_login_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT users_pkey PRIMARY KEY (id),
    CONSTRAINT users_username_key UNIQUE (username)
);

-- Sequences & identity columns (preserving historical sequence names for upgrades).
CREATE SEQUENCE IF NOT EXISTS of_acme_accounts_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_acme_accounts_id_seq OWNED BY of_acme_accounts.id;
ALTER TABLE of_acme_accounts ALTER COLUMN id SET DEFAULT nextval('of_acme_accounts_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_apply_logs_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_apply_logs_id_seq OWNED BY of_apply_logs.id;
ALTER TABLE of_apply_logs ALTER COLUMN id SET DEFAULT nextval('of_apply_logs_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_cf_connections_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_cf_connections_id_seq OWNED BY of_cf_connections.id;
ALTER TABLE of_cf_connections ALTER COLUMN id SET DEFAULT nextval('of_cf_connections_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_cf_pointing_groups_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_cf_pointing_groups_id_seq OWNED BY of_cf_pointing_groups.id;
ALTER TABLE of_cf_pointing_groups ALTER COLUMN id SET DEFAULT nextval('of_cf_pointing_groups_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_cf_pointing_members_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_cf_pointing_members_id_seq OWNED BY of_cf_pointing_members.id;
ALTER TABLE of_cf_pointing_members ALTER COLUMN id SET DEFAULT nextval('of_cf_pointing_members_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_dns_accounts_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_dns_accounts_id_seq OWNED BY of_dns_accounts.id;
ALTER TABLE of_dns_accounts ALTER COLUMN id SET DEFAULT nextval('of_dns_accounts_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_node_health_events_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_node_health_events_id_seq OWNED BY of_node_health_events.id;
ALTER TABLE of_node_health_events ALTER COLUMN id SET DEFAULT nextval('of_node_health_events_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_node_system_profiles_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_node_system_profiles_id_seq OWNED BY of_node_system_profiles.id;
ALTER TABLE of_node_system_profiles ALTER COLUMN id SET DEFAULT nextval('of_node_system_profiles_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_nodes_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_nodes_id_seq OWNED BY of_nodes.id;
ALTER TABLE of_nodes ALTER COLUMN id SET DEFAULT nextval('of_nodes_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_origins_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_origins_id_seq OWNED BY of_origins.id;
ALTER TABLE of_origins ALTER COLUMN id SET DEFAULT nextval('of_origins_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_pages_deployment_files_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_pages_deployment_files_id_seq OWNED BY of_pages_deployment_files.id;
ALTER TABLE of_pages_deployment_files ALTER COLUMN id SET DEFAULT nextval('of_pages_deployment_files_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_pages_deployments_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_pages_deployments_id_seq OWNED BY of_pages_deployments.id;
ALTER TABLE of_pages_deployments ALTER COLUMN id SET DEFAULT nextval('of_pages_deployments_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_pages_project_sources_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_pages_project_sources_id_seq OWNED BY of_pages_project_sources.id;
ALTER TABLE of_pages_project_sources ALTER COLUMN id SET DEFAULT nextval('of_pages_project_sources_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_pages_projects_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_pages_projects_id_seq OWNED BY of_pages_projects.id;
ALTER TABLE of_pages_projects ALTER COLUMN id SET DEFAULT nextval('of_pages_projects_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_proxy_routes_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_proxy_routes_id_seq OWNED BY of_proxy_routes.id;
ALTER TABLE of_proxy_routes ALTER COLUMN id SET DEFAULT nextval('of_proxy_routes_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_tls_certificates_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_tls_certificates_id_seq OWNED BY of_tls_certificates.id;
ALTER TABLE of_tls_certificates ALTER COLUMN id SET DEFAULT nextval('of_tls_certificates_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_waf_ip_groups_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_waf_ip_groups_id_seq OWNED BY of_waf_ip_groups.id;
ALTER TABLE of_waf_ip_groups ALTER COLUMN id SET DEFAULT nextval('of_waf_ip_groups_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_waf_rule_group_bindings_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_waf_rule_group_bindings_id_seq OWNED BY of_waf_rule_group_bindings.id;
ALTER TABLE of_waf_rule_group_bindings ALTER COLUMN id SET DEFAULT nextval('of_waf_rule_group_bindings_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_waf_rule_groups_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_waf_rule_groups_id_seq OWNED BY of_waf_rule_groups.id;
ALTER TABLE of_waf_rule_groups ALTER COLUMN id SET DEFAULT nextval('of_waf_rule_groups_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_zone_domains_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_zone_domains_id_seq OWNED BY of_zone_domains.id;
ALTER TABLE of_zone_domains ALTER COLUMN id SET DEFAULT nextval('of_zone_domains_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS of_zones_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE of_zones_id_seq OWNED BY of_zones.id;
ALTER TABLE of_zones ALTER COLUMN id SET DEFAULT nextval('of_zones_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS access_tokens_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE access_tokens_id_seq OWNED BY w_access_tokens.id;
ALTER TABLE w_access_tokens ALTER COLUMN id SET DEFAULT nextval('access_tokens_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS auth_sources_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE auth_sources_id_seq OWNED BY w_auth_sources.id;
ALTER TABLE w_auth_sources ALTER COLUMN id SET DEFAULT nextval('auth_sources_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS external_accounts_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE external_accounts_id_seq OWNED BY w_external_accounts.id;
ALTER TABLE w_external_accounts ALTER COLUMN id SET DEFAULT nextval('external_accounts_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS w_push_channels_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE w_push_channels_id_seq OWNED BY w_push_channels.id;
ALTER TABLE w_push_channels ALTER COLUMN id SET DEFAULT nextval('w_push_channels_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS w_push_events_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE w_push_events_id_seq OWNED BY w_push_events.id;
ALTER TABLE w_push_events ALTER COLUMN id SET DEFAULT nextval('w_push_events_id_seq'::regclass);
CREATE SEQUENCE IF NOT EXISTS w_push_histories_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE w_push_histories_id_seq OWNED BY w_push_histories.id;
ALTER TABLE w_push_histories ALTER COLUMN id SET DEFAULT nextval('w_push_histories_id_seq'::regclass);
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema() AND table_name = 'w_schedules' AND column_name = 'id' AND is_identity = 'YES'
    ) THEN
        ALTER TABLE w_schedules ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (SEQUENCE NAME schedules_id_seq START WITH 100 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1);
    END IF;
END $$;
-- +goose StatementEnd
CREATE SEQUENCE IF NOT EXISTS templates_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE templates_id_seq OWNED BY w_templates.id;
ALTER TABLE w_templates ALTER COLUMN id SET DEFAULT nextval('templates_id_seq'::regclass);

-- Indexes.
CREATE INDEX IF NOT EXISTS idx_of_apply_logs_created_at ON of_apply_logs USING btree (created_at);
CREATE INDEX IF NOT EXISTS idx_of_apply_logs_node_id ON of_apply_logs USING btree (node_id);
CREATE INDEX IF NOT EXISTS idx_of_cf_connections_dns_account_id ON of_cf_connections USING btree (dns_account_id);
CREATE INDEX IF NOT EXISTS idx_of_cf_pointing_groups_active_node_id ON of_cf_pointing_groups USING btree (active_node_id);
CREATE INDEX IF NOT EXISTS idx_of_cf_pointing_groups_backup_node_id ON of_cf_pointing_groups USING btree (backup_node_id);
CREATE INDEX IF NOT EXISTS idx_of_cf_pointing_groups_primary_node_id ON of_cf_pointing_groups USING btree (primary_node_id);
CREATE INDEX IF NOT EXISTS idx_of_cf_pointing_members_group_id ON of_cf_pointing_members USING btree (group_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_cf_pointing_members_zone_domain_id ON of_cf_pointing_members USING btree (zone_domain_id);
CREATE INDEX IF NOT EXISTS idx_of_config_versions_is_active ON of_config_versions USING btree (is_active);
CREATE INDEX IF NOT EXISTS idx_of_node_health_events_event_type ON of_node_health_events USING btree (event_type);
CREATE INDEX IF NOT EXISTS idx_of_node_health_events_first_triggered_at ON of_node_health_events USING btree (first_triggered_at);
CREATE INDEX IF NOT EXISTS idx_of_node_health_events_last_triggered_at ON of_node_health_events USING btree (last_triggered_at);
CREATE INDEX IF NOT EXISTS idx_of_node_health_events_node_id ON of_node_health_events USING btree (node_id);
CREATE INDEX IF NOT EXISTS idx_of_node_health_events_reported_at ON of_node_health_events USING btree (reported_at);
CREATE INDEX IF NOT EXISTS idx_of_node_health_events_resolved_at ON of_node_health_events USING btree (resolved_at);
CREATE INDEX IF NOT EXISTS idx_of_node_health_events_status ON of_node_health_events USING btree (status);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_node_system_profiles_node_id ON of_node_system_profiles USING btree (node_id);
CREATE INDEX IF NOT EXISTS idx_of_node_system_profiles_reported_at ON of_node_system_profiles USING btree (reported_at);
CREATE INDEX IF NOT EXISTS idx_of_nodes_access_token ON of_nodes USING btree (access_token);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_nodes_node_id ON of_nodes USING btree (node_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_origins_address ON of_origins USING btree (address);
CREATE INDEX IF NOT EXISTS idx_of_pages_deployment_files_deployment_id ON of_pages_deployment_files USING btree (deployment_id);
CREATE INDEX IF NOT EXISTS idx_of_pages_deployments_checksum ON of_pages_deployments USING btree (checksum);
CREATE INDEX IF NOT EXISTS idx_of_pages_deployments_project_id ON of_pages_deployments USING btree (project_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_pages_deployments_project_number ON of_pages_deployments USING btree (project_id, deployment_number);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_pages_deployments_source_revision ON of_pages_deployments USING btree (project_id, source_identity, source_revision) WHERE ((source_identity IS NOT NULL) AND (source_revision IS NOT NULL));
CREATE INDEX IF NOT EXISTS idx_of_pages_deployments_status ON of_pages_deployments USING btree (status);
CREATE INDEX IF NOT EXISTS idx_of_pages_deployments_upload_id ON of_pages_deployments USING btree (upload_id);
CREATE INDEX IF NOT EXISTS idx_of_pages_project_source_runtime_next_check_at ON of_pages_project_source_runtime USING btree (next_check_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_pages_project_sources_project_id ON of_pages_project_sources USING btree (project_id);
CREATE INDEX IF NOT EXISTS idx_of_pages_projects_active_deployment_id ON of_pages_projects USING btree (active_deployment_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_pages_projects_slug ON of_pages_projects USING btree (slug);
CREATE INDEX IF NOT EXISTS idx_of_proxy_routes_origin_id ON of_proxy_routes USING btree (origin_id);
CREATE INDEX IF NOT EXISTS idx_of_proxy_routes_pages_project_id ON of_proxy_routes USING btree (pages_project_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_proxy_routes_site_name ON of_proxy_routes USING btree (site_name);
CREATE INDEX IF NOT EXISTS idx_of_proxy_routes_tunnel_node_id ON of_proxy_routes USING btree (tunnel_node_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_tls_certificates_name ON of_tls_certificates USING btree (name);
CREATE INDEX IF NOT EXISTS idx_of_waf_ip_groups_next_sync_at ON of_waf_ip_groups USING btree (next_sync_at);
CREATE INDEX IF NOT EXISTS idx_of_waf_ip_groups_type ON of_waf_ip_groups USING btree (type);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_waf_group_route ON of_waf_rule_group_bindings USING btree (rule_group_id, proxy_route_id);
CREATE INDEX IF NOT EXISTS idx_of_waf_rule_group_bindings_proxy_route_id ON of_waf_rule_group_bindings USING btree (proxy_route_id);
CREATE INDEX IF NOT EXISTS idx_of_waf_rule_groups_is_global ON of_waf_rule_groups USING btree (is_global);
CREATE INDEX IF NOT EXISTS idx_of_zone_domains_cert_id ON of_zone_domains USING btree (cert_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_zone_domains_domain ON of_zone_domains USING btree (domain);
CREATE INDEX IF NOT EXISTS idx_of_zone_domains_proxy_route_id ON of_zone_domains USING btree (proxy_route_id);
CREATE INDEX IF NOT EXISTS idx_of_zone_domains_zone_id ON of_zone_domains USING btree (zone_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_of_zones_domain ON of_zones USING btree (domain);
CREATE INDEX IF NOT EXISTS idx_w_access_tokens_user_id ON w_access_tokens USING btree (user_id);
CREATE INDEX IF NOT EXISTS idx_w_auth_sources_is_active ON w_auth_sources USING btree (is_active);
CREATE INDEX IF NOT EXISTS idx_w_external_accounts_auth_source_id ON w_external_accounts USING btree (auth_source_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_w_external_accounts_source_external ON w_external_accounts USING btree (auth_source_id, external_id);
CREATE INDEX IF NOT EXISTS idx_w_external_accounts_user_id ON w_external_accounts USING btree (user_id);
CREATE INDEX IF NOT EXISTS idx_w_push_channels_enabled ON w_push_channels USING btree (enabled);
CREATE INDEX IF NOT EXISTS idx_w_push_channels_name ON w_push_channels USING btree (name);
CREATE INDEX IF NOT EXISTS idx_w_push_events_enabled ON w_push_events USING btree (enabled);
CREATE INDEX IF NOT EXISTS idx_w_push_events_task_type ON w_push_events USING btree (task_type);
CREATE INDEX IF NOT EXISTS idx_w_push_histories_created ON w_push_histories USING btree (created_at);
CREATE INDEX IF NOT EXISTS idx_w_push_histories_event ON w_push_histories USING btree (event_key);
CREATE INDEX IF NOT EXISTS idx_w_schedules_is_active ON w_schedules USING btree (is_active);
CREATE INDEX IF NOT EXISTS idx_w_task_executions_created_at ON w_task_executions USING btree (created_at);
CREATE INDEX IF NOT EXISTS idx_w_task_executions_started_at ON w_task_executions USING btree (started_at);
CREATE INDEX IF NOT EXISTS idx_w_task_executions_status ON w_task_executions USING btree (status);
CREATE INDEX IF NOT EXISTS idx_w_task_executions_task_type ON w_task_executions USING btree (task_type);
CREATE INDEX IF NOT EXISTS idx_w_templates_created_at ON w_templates USING btree (created_at);
CREATE INDEX IF NOT EXISTS idx_w_templates_is_system ON w_templates USING btree (is_system);
CREATE INDEX IF NOT EXISTS idx_w_templates_updated_at ON w_templates USING btree (updated_at);
CREATE INDEX IF NOT EXISTS idx_w_uploads_file_path ON w_uploads USING btree (file_path);
CREATE INDEX IF NOT EXISTS idx_w_uploads_hash ON w_uploads USING btree (hash);
CREATE INDEX IF NOT EXISTS idx_w_uploads_hash_file_size_status ON w_uploads USING btree (hash, file_size, status);
CREATE INDEX IF NOT EXISTS idx_w_uploads_status_created_at ON w_uploads USING btree (status, created_at);
CREATE INDEX IF NOT EXISTS idx_w_uploads_type ON w_uploads USING btree (type);
CREATE INDEX IF NOT EXISTS idx_w_uploads_user_id ON w_uploads USING btree (user_id);
CREATE INDEX IF NOT EXISTS idx_w_users_created_at ON w_users USING btree (created_at);
CREATE INDEX IF NOT EXISTS idx_w_users_email ON w_users USING btree (email);
CREATE INDEX IF NOT EXISTS idx_w_users_is_active ON w_users USING btree (is_active);
CREATE INDEX IF NOT EXISTS idx_w_users_last_login_at ON w_users USING btree (last_login_at);

-- +goose Down
DROP TABLE IF EXISTS w_users;
DROP TABLE IF EXISTS w_uploads;
DROP TABLE IF EXISTS w_upload_stats;
DROP TABLE IF EXISTS w_templates;
DROP TABLE IF EXISTS w_task_executions;
DROP TABLE IF EXISTS w_system_configs;
DROP TABLE IF EXISTS w_schedules;
DROP TABLE IF EXISTS w_push_histories;
DROP TABLE IF EXISTS w_push_events;
DROP TABLE IF EXISTS w_push_channels;
DROP TABLE IF EXISTS w_external_accounts;
DROP TABLE IF EXISTS w_auth_sources;
DROP TABLE IF EXISTS w_access_tokens;
DROP TABLE IF EXISTS of_zones;
DROP TABLE IF EXISTS of_zone_domains;
DROP TABLE IF EXISTS of_waf_rule_groups;
DROP TABLE IF EXISTS of_waf_rule_group_bindings;
DROP TABLE IF EXISTS of_waf_ip_groups;
DROP TABLE IF EXISTS of_tls_certificates;
DROP TABLE IF EXISTS of_proxy_routes;
DROP TABLE IF EXISTS of_pages_projects;
DROP TABLE IF EXISTS of_pages_project_sources;
DROP TABLE IF EXISTS of_pages_project_source_runtime;
DROP TABLE IF EXISTS of_pages_deployments;
DROP TABLE IF EXISTS of_pages_deployment_files;
DROP TABLE IF EXISTS of_origins;
DROP TABLE IF EXISTS of_nodes;
DROP TABLE IF EXISTS of_node_system_profiles;
DROP TABLE IF EXISTS of_node_health_events;
DROP TABLE IF EXISTS of_dns_accounts;
DROP TABLE IF EXISTS of_config_versions;
DROP TABLE IF EXISTS of_cf_pointing_members;
DROP TABLE IF EXISTS of_cf_pointing_groups;
DROP TABLE IF EXISTS of_cf_connections;
DROP TABLE IF EXISTS of_apply_logs;
DROP TABLE IF EXISTS of_acme_accounts;
