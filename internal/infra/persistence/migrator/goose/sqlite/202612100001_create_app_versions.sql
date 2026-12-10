-- +goose Up
CREATE TABLE IF NOT EXISTS w_app_versions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    version VARCHAR(64) NOT NULL UNIQUE,
    title VARCHAR(200) NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    notice_kind VARCHAR(32) NOT NULL DEFAULT 'upgrade',
    notice_scope VARCHAR(32) NOT NULL DEFAULT 'admin',
    require_consent BOOLEAN NOT NULL DEFAULT FALSE,
    is_applied BOOLEAN NOT NULL DEFAULT FALSE,
    applied_at DATETIME,
    apply_error TEXT NOT NULL DEFAULT '',
    is_confirmed BOOLEAN NOT NULL DEFAULT FALSE,
    confirmed_by BIGINT NOT NULL DEFAULT 0,
    confirmed_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_w_app_versions_is_applied ON w_app_versions (is_applied);
CREATE INDEX IF NOT EXISTS idx_w_app_versions_is_confirmed ON w_app_versions (is_confirmed);
CREATE INDEX IF NOT EXISTS idx_w_app_versions_notice_scope ON w_app_versions (notice_scope);

CREATE TABLE IF NOT EXISTS w_app_version_acks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    version VARCHAR(64) NOT NULL,
    user_id BIGINT NOT NULL,
    accepted BOOLEAN NOT NULL DEFAULT TRUE,
    confirmed_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS uidx_w_app_version_acks_version_user ON w_app_version_acks (version, user_id);
CREATE INDEX IF NOT EXISTS idx_w_app_version_acks_user_id ON w_app_version_acks (user_id);

-- +goose Down
DROP TABLE IF EXISTS w_app_version_acks;
DROP TABLE IF EXISTS w_app_versions;
