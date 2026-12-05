-- +goose Up
CREATE TABLE w_automation_idempotency (
    user_id BIGINT NOT NULL,
    operation_id TEXT NOT NULL,
    key_hash TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    request_id TEXT NOT NULL,
    started_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    state TEXT NOT NULL,
    response TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, operation_id, key_hash)
);
CREATE INDEX idx_automation_idempotency_expires ON w_automation_idempotency (expires_at);

CREATE TABLE w_automation_audit_logs (
    request_id TEXT PRIMARY KEY NOT NULL,
    user_id BIGINT NOT NULL DEFAULT 0,
    username TEXT NOT NULL DEFAULT '',
    grant_id TEXT NOT NULL DEFAULT '',
    transport TEXT NOT NULL,
    client_ip TEXT NOT NULL DEFAULT '',
    operation_id TEXT NOT NULL DEFAULT '',
    effect TEXT NOT NULL DEFAULT '',
    method TEXT NOT NULL,
    path TEXT NOT NULL,
    target_summary TEXT NOT NULL DEFAULT '',
    key_hash TEXT NOT NULL DEFAULT '',
    idempotent_replayed BOOLEAN NOT NULL DEFAULT FALSE,
    status_code INTEGER NOT NULL DEFAULT 0,
    error_code TEXT NOT NULL DEFAULT '',
    duration_ms BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_automation_audit_created ON w_automation_audit_logs (created_at, request_id);

INSERT INTO w_schedules (name, task_type, cron, payload, is_active, hide_success_log, created_at, updated_at)
SELECT 'OpenFlare 自动化记录清理', 'of_automation_cleanup', '37 * * * *', '{}', TRUE, TRUE, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
WHERE NOT EXISTS (SELECT 1 FROM w_schedules WHERE task_type = 'of_automation_cleanup');

-- +goose Down
DELETE FROM w_schedules WHERE task_type = 'of_automation_cleanup' AND name = 'OpenFlare 自动化记录清理';
DROP TABLE w_automation_audit_logs;
DROP TABLE w_automation_idempotency;
