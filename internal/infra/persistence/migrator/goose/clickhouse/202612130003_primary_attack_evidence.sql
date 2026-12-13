-- +goose Up
ALTER TABLE of_request_security_events ADD COLUMN IF NOT EXISTS effective_attack_rule Nullable(Bool);

-- +goose Down
ALTER TABLE of_request_security_events DROP COLUMN IF EXISTS effective_attack_rule;
