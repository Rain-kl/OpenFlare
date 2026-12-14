-- +goose Up
ALTER TABLE of_attack_groups ADD COLUMN block_threshold INTEGER NOT NULL DEFAULT 70;

-- +goose Down
ALTER TABLE of_attack_groups DROP COLUMN block_threshold;
