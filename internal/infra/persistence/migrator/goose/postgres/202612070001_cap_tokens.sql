-- +goose Up
CREATE TABLE w_cap_tokens (
    token_key TEXT PRIMARY KEY NOT NULL,
    token_value TEXT NOT NULL,
    expires_at BIGINT NOT NULL
);
CREATE INDEX idx_cap_tokens_expiry ON w_cap_tokens (expires_at);

-- +goose Down
DROP TABLE w_cap_tokens;
