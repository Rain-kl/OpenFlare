-- +goose Up
ALTER TABLE of_nodes ADD COLUMN compute_capacity_json TEXT NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN compute_capacity_at TIMESTAMPTZ;
ALTER TABLE of_nodes ADD COLUMN compute_direct_url VARCHAR(512) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE of_nodes DROP COLUMN compute_direct_url;
ALTER TABLE of_nodes DROP COLUMN compute_capacity_at;
ALTER TABLE of_nodes DROP COLUMN compute_capacity_json;
