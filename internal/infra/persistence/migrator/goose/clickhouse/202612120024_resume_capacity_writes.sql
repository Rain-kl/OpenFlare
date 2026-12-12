-- +goose Up
-- Retire only the publisher. The historical table remains available under
-- its existing 30-day TTL, including after an interrupted cutover.
DROP VIEW IF EXISTS of_node_metric_capacity_hourly_mv SYNC;
-- Only the derived migration scratch table is disposable.
DROP TABLE IF EXISTS of_node_capacity_seed_202612120021 SYNC;
ALTER TABLE of_node_capacity_samples DROP CONSTRAINT IF EXISTS of_capacity_verified;
ALTER TABLE of_node_capacity_hours DROP CONSTRAINT IF EXISTS of_capacity_verified;
ALTER TABLE of_node_metric_capacity_hourly DROP CONSTRAINT IF EXISTS of_capacity_offline;
ALTER TABLE of_node_metric_snapshots DROP CONSTRAINT IF EXISTS of_capacity_offline;
-- +goose Down
SELECT throwIf(1,'Capacity migration is forward only');
