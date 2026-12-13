-- +goose Up
ALTER TABLE of_request_security_events ADD COLUMN effective_attack_rule BOOLEAN;

-- +goose Down
ALTER TABLE of_request_security_events DROP COLUMN effective_attack_rule;
