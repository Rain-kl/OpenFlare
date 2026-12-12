-- +goose Up
ALTER TABLE of_node_access_logs
    ADD COLUMN IF NOT EXISTS detail_state String DEFAULT '',
    ADD CONSTRAINT IF NOT EXISTS valid_detail_state CHECK (
        detail_state = ''
        OR (request_id != '' AND detail_state IN ('disabled', 'not_observed', 'over_limit'))
        OR (request_id != '' AND detail_state = 'collected' AND waf_action IN ('blocked', 'observed'))
    );

-- +goose Down
ALTER TABLE of_node_access_logs
    DROP CONSTRAINT IF EXISTS valid_detail_state,
    DROP COLUMN IF EXISTS detail_state;
