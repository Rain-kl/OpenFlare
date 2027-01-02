-- +goose Up
CREATE TABLE IF NOT EXISTS w_inbox_messages (
    id BIGSERIAL PRIMARY KEY,
    source VARCHAR(64) NOT NULL DEFAULT '',
    event_id VARCHAR(191) NOT NULL DEFAULT '',
    priority VARCHAR(8) NOT NULL DEFAULT 'P3',
    title VARCHAR(255) NOT NULL DEFAULT '',
    content TEXT NOT NULL DEFAULT '',
    link VARCHAR(512) NOT NULL DEFAULT '',
    link_text VARCHAR(128) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_inbox_messages_source_event
    ON w_inbox_messages (source, event_id);

CREATE INDEX IF NOT EXISTS idx_inbox_messages_created_id
    ON w_inbox_messages (created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_messages_priority_source
    ON w_inbox_messages (priority, source);

CREATE TABLE IF NOT EXISTS w_inbox_recipients (
    user_id BIGINT NOT NULL,
    message_id BIGINT NOT NULL,
    read_at TIMESTAMPTZ NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_inbox_recipients_user_message
    ON w_inbox_recipients (user_id, message_id);

CREATE INDEX IF NOT EXISTS idx_inbox_recipients_user_read_msg
    ON w_inbox_recipients (user_id, read_at, message_id DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_recipients_message_id
    ON w_inbox_recipients (message_id);

-- +goose Down
DROP TABLE IF EXISTS w_inbox_recipients;
DROP TABLE IF EXISTS w_inbox_messages;
