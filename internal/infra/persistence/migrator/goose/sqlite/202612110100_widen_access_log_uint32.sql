-- +goose Up
-- SQLite INTEGER already represents the full uint32 range.
SELECT 1;

-- +goose Down
SELECT 1;
