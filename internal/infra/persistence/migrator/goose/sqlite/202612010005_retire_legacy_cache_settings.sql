-- +goose Up
-- A zero OFC quota previously disabled Pages disk caching only. Policies
-- that had HTTP caching enabled inherit the new shared default.
UPDATE of_performance_policies
SET settings_json = json_remove(settings_json, '$.ofc_disk_capacity_mib')
WHERE json_extract(settings_json, '$.ofc_disk_capacity_mib') = 0
  AND COALESCE(json_extract(settings_json, '$.cache_enabled'), 1) = 1;

UPDATE of_performance_policies
SET settings_json = json_remove(settings_json,
    '$.cache_ofc_enabled', '$.cache_capacity_mib', '$.cache_disk_capacity_mib',
    '$.cache_disk_inactive_seconds', '$.cache_disk_reading_max', '$.cache_disk_writing_max', '$.ofc_peer_port');

-- +goose Down
SELECT 1;
