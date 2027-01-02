-- +goose Up
CREATE TABLE IF NOT EXISTS w_inbox_messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    source TEXT NOT NULL DEFAULT '',
    event_id TEXT NOT NULL DEFAULT '',
    priority TEXT NOT NULL DEFAULT 'P3',
    title TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL DEFAULT '',
    link TEXT NOT NULL DEFAULT '',
    link_text TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_inbox_messages_source_event
    ON w_inbox_messages (source, event_id);

CREATE INDEX IF NOT EXISTS idx_inbox_messages_created_id
    ON w_inbox_messages (created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_messages_priority_source
    ON w_inbox_messages (priority, source);

CREATE TABLE IF NOT EXISTS w_inbox_recipients (
    user_id INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    read_at DATETIME NULL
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
