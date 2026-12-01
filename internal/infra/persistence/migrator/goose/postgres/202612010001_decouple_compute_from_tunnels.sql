-- +goose Up
DROP INDEX IF EXISTS idx_of_tunnels_compute_node_id;
ALTER TABLE of_tunnels DROP COLUMN compute_call_seed;
ALTER TABLE of_tunnels DROP COLUMN compute_node_id;

-- +goose Down
ALTER TABLE of_tunnels ADD COLUMN compute_node_id BIGINT;
ALTER TABLE of_tunnels ADD COLUMN compute_call_seed VARCHAR(43) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_of_tunnels_compute_node_id ON of_tunnels (compute_node_id);
