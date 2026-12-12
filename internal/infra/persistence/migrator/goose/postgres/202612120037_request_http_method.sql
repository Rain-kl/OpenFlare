-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN http_method TEXT NOT NULL DEFAULT ''
    CONSTRAINT valid_http_method CHECK (
        http_method = ''
        OR (request_id <> '' AND http_method IN ('GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS', 'CONNECT', 'TRACE', 'OTHER'))
    );

-- +goose Down
ALTER TABLE of_node_access_logs DROP COLUMN http_method;
