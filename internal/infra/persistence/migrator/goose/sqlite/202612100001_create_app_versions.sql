-- +goose Up
CREATE TABLE IF NOT EXISTS w_app_versions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    version VARCHAR(64) NOT NULL UNIQUE,
    title VARCHAR(200) NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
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

-- +goose Down
DROP TABLE IF EXISTS w_app_versions;
