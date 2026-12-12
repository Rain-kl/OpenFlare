-- +goose Up
ALTER TABLE of_node_access_logs
    ADD COLUMN IF NOT EXISTS http_method String DEFAULT '',
    ADD CONSTRAINT IF NOT EXISTS valid_http_method CHECK (
        http_method = ''
        OR (request_id <> '' AND http_method IN ('GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS', 'CONNECT', 'TRACE', 'OTHER'))
    );

-- +goose Down
ALTER TABLE of_node_access_logs
    DROP CONSTRAINT IF EXISTS valid_http_method,
    DROP COLUMN IF EXISTS http_method;
