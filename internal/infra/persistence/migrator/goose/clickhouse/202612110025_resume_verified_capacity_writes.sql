-- +goose Up
ALTER TABLE of_node_capacity_samples DROP CONSTRAINT IF EXISTS of_capacity_verified;
ALTER TABLE of_node_metric_snapshots DROP CONSTRAINT IF EXISTS of_capacity_offline;
SYSTEM START MERGES of_node_metric_snapshots;
SYSTEM START MERGES of_node_capacity_hours;
ALTER TABLE of_node_capacity_hours DROP CONSTRAINT IF EXISTS of_capacity_verified;
-- +goose Down
SELECT 1;
