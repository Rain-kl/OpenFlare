-- +goose Up
ALTER TABLE of_request_details
    DROP CONSTRAINT IF EXISTS detail_bounded,
    ADD CONSTRAINT detail_bounded CHECK expires_at_unix_us > 0 AND length(detail_json) BETWEEN 1 AND 131072;

-- +goose Down
ALTER TABLE of_request_details
    DROP CONSTRAINT IF EXISTS detail_bounded,
    ADD CONSTRAINT detail_bounded CHECK expires_at_unix_us > 0 AND length(detail_json) BETWEEN 1 AND 24576;
