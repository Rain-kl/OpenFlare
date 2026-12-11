-- +goose Up
INSERT INTO of_access_hour_store(slot,origin) SELECT 1,replaceAll(toString(generateUUIDv4()),'-','') WHERE NOT EXISTS (SELECT 1 FROM of_access_hour_store);

-- +goose Down
SELECT throwIf(1, 'Retained hourly counters: this migration is forward only');
