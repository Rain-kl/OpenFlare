-- +goose Up
-- A zero OFC quota previously disabled Pages disk caching only. Policies
-- that had HTTP caching enabled inherit the new shared default.
UPDATE of_performance_policies
SET settings_json = (settings_json::jsonb - 'ofc_disk_capacity_mib')::text
WHERE settings_json::jsonb ->> 'ofc_disk_capacity_mib' = '0'
  AND COALESCE(settings_json::jsonb ->> 'cache_enabled', 'true') = 'true';

UPDATE of_performance_policies
SET settings_json = (settings_json::jsonb - ARRAY[
    'cache_ofc_enabled', 'cache_capacity_mib', 'cache_disk_capacity_mib',
    'cache_disk_inactive_seconds', 'cache_disk_reading_max', 'cache_disk_writing_max', 'ofc_peer_port'
])::text;

-- +goose Down
SELECT 1;
