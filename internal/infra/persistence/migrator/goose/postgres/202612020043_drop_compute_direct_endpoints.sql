-- +goose Up
ALTER TABLE of_nodes DROP COLUMN compute_direct_url;
ALTER TABLE of_nodes DROP COLUMN compute_direct_listen;
ALTER TABLE of_nodes DROP COLUMN compute_advertised_direct_url;

-- +goose Down
ALTER TABLE of_nodes ADD COLUMN compute_direct_url VARCHAR(512) NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN compute_direct_listen VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN compute_advertised_direct_url VARCHAR(512) NOT NULL DEFAULT '';
