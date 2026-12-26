-- +goose Up
ALTER TABLE of_nodes ADD COLUMN ipv4_override VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN ipv6_override VARCHAR(64) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE of_nodes DROP COLUMN ipv6_override;
ALTER TABLE of_nodes DROP COLUMN ipv4_override;
