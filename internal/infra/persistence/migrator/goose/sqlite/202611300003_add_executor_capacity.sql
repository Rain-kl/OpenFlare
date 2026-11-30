-- +goose Up
ALTER TABLE of_nodes ADD COLUMN compute_capacity_json TEXT NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN compute_capacity_at DATETIME;

-- +goose Down
ALTER TABLE of_nodes DROP COLUMN compute_capacity_at;
ALTER TABLE of_nodes DROP COLUMN compute_capacity_json;
