-- +goose Up
UPDATE of_waf_ip_groups
SET sync_interval_minutes = 5
WHERE builtin_key = 'high_risk' AND sync_interval_minutes = 1440 AND last_synced_at IS NULL;

-- +goose Down
UPDATE of_waf_ip_groups
SET sync_interval_minutes = 1440
WHERE builtin_key = 'high_risk' AND sync_interval_minutes = 5 AND last_synced_at IS NULL;
