-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN detail_state TEXT NOT NULL DEFAULT ''
    CONSTRAINT valid_detail_state CHECK (
        detail_state = ''
        OR (request_id <> '' AND detail_state IN ('disabled', 'not_observed', 'over_limit'))
        OR (request_id <> '' AND detail_state = 'collected' AND waf_action IN ('blocked', 'observed'))
    );

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN detail_state;
