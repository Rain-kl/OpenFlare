-- +goose Up
CREATE TABLE of_request_details_new (
    access_log_id INTEGER NOT NULL CHECK (typeof(access_log_id) = 'integer' AND access_log_id > 0),
    logged_at DATETIME NOT NULL,
    request_id TEXT NOT NULL CHECK (typeof(request_id) = 'text' AND length(request_id) = 32 AND length(CAST(request_id AS BLOB)) = 32 AND request_id NOT GLOB '*[^0-9a-f]*' AND request_id <> '00000000000000000000000000000000'),
    node_id TEXT NOT NULL CHECK (typeof(node_id) = 'text' AND length(CAST(node_id AS BLOB)) BETWEEN 1 AND 64),
    site_route_id INTEGER NOT NULL CHECK (typeof(site_route_id) = 'integer' AND site_route_id > 0),
    site_release_sequence INTEGER NOT NULL CHECK (typeof(site_release_sequence) = 'integer' AND site_release_sequence > 0),
    site_payload_checksum TEXT NOT NULL CHECK (typeof(site_payload_checksum) = 'text' AND length(site_payload_checksum) = 64 AND length(CAST(site_payload_checksum AS BLOB)) = 64 AND site_payload_checksum NOT GLOB '*[^0-9a-f]*'),
    expires_at_unix_us INTEGER NOT NULL CHECK (typeof(expires_at_unix_us) = 'integer' AND expires_at_unix_us > 0),
    detail_json TEXT NOT NULL CHECK (typeof(detail_json) = 'text' AND length(CAST(detail_json AS BLOB)) BETWEEN 1 AND 131072),
    PRIMARY KEY (access_log_id, logged_at)
);
INSERT INTO of_request_details_new (access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json)
SELECT access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json
FROM of_request_details;
DROP TABLE of_request_details;
ALTER TABLE of_request_details_new RENAME TO of_request_details;
CREATE INDEX idx_request_details_expiry ON of_request_details (expires_at_unix_us);
CREATE INDEX idx_request_details_retention ON of_request_details (logged_at);
CREATE INDEX idx_request_details_node_retention ON of_request_details (node_id, logged_at);

-- +goose Down
CREATE TABLE of_request_details_old (
    access_log_id INTEGER NOT NULL CHECK (typeof(access_log_id) = 'integer' AND access_log_id > 0),
    logged_at DATETIME NOT NULL,
    request_id TEXT NOT NULL CHECK (typeof(request_id) = 'text' AND length(request_id) = 32 AND length(CAST(request_id AS BLOB)) = 32 AND request_id NOT GLOB '*[^0-9a-f]*' AND request_id <> '00000000000000000000000000000000'),
    node_id TEXT NOT NULL CHECK (typeof(node_id) = 'text' AND length(CAST(node_id AS BLOB)) BETWEEN 1 AND 64),
    site_route_id INTEGER NOT NULL CHECK (typeof(site_route_id) = 'integer' AND site_route_id > 0),
    site_release_sequence INTEGER NOT NULL CHECK (typeof(site_release_sequence) = 'integer' AND site_release_sequence > 0),
    site_payload_checksum TEXT NOT NULL CHECK (typeof(site_payload_checksum) = 'text' AND length(site_payload_checksum) = 64 AND length(CAST(site_payload_checksum AS BLOB)) = 64 AND site_payload_checksum NOT GLOB '*[^0-9a-f]*'),
    expires_at_unix_us INTEGER NOT NULL CHECK (typeof(expires_at_unix_us) = 'integer' AND expires_at_unix_us > 0),
    detail_json TEXT NOT NULL CHECK (typeof(detail_json) = 'text' AND length(CAST(detail_json AS BLOB)) BETWEEN 1 AND 24576),
    PRIMARY KEY (access_log_id, logged_at)
);
INSERT INTO of_request_details_old (access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json)
SELECT access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, detail_json
FROM of_request_details
WHERE length(CAST(detail_json AS BLOB)) <= 24576;
DROP TABLE of_request_details;
ALTER TABLE of_request_details_old RENAME TO of_request_details;
CREATE INDEX idx_request_details_expiry ON of_request_details (expires_at_unix_us);
CREATE INDEX idx_request_details_retention ON of_request_details (logged_at);
CREATE INDEX idx_request_details_node_retention ON of_request_details (node_id, logged_at);
