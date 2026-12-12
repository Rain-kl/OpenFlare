-- +goose Up
ALTER TABLE of_node_access_logs ADD COLUMN detection_count INTEGER NOT NULL DEFAULT 0 CHECK (typeof(detection_count) = 'integer' AND detection_count BETWEEN 0 AND 32 AND (detection_count = 0 OR request_id <> ''));
ALTER TABLE of_node_access_logs ADD COLUMN detections_truncated INTEGER NOT NULL DEFAULT 0 CHECK (detections_truncated IN (0,1) AND (detections_truncated = 0 OR request_id <> ''));

CREATE TABLE of_request_security_events (
    event_id TEXT NOT NULL CHECK (typeof(event_id) = 'text' AND length(event_id) = 32 AND length(CAST(event_id AS BLOB)) = 32 AND event_id NOT GLOB '*[^0-9a-f]*' AND event_id <> '00000000000000000000000000000000'),
    access_log_id INTEGER NOT NULL CHECK (typeof(access_log_id) = 'integer' AND access_log_id > 0),
    request_id TEXT NOT NULL CHECK (typeof(request_id) = 'text' AND length(request_id) = 32 AND length(CAST(request_id AS BLOB)) = 32 AND request_id NOT GLOB '*[^0-9a-f]*' AND request_id <> '00000000000000000000000000000000' AND request_id <> event_id),
    node_id TEXT NOT NULL CHECK (length(CAST(node_id AS BLOB)) BETWEEN 1 AND 64),
    logged_at DATETIME NOT NULL,
    ordinal INTEGER NOT NULL CHECK (typeof(ordinal) = 'integer' AND ordinal BETWEEN 1 AND 32),
    flow_id INTEGER NOT NULL CHECK (typeof(flow_id) = 'integer' AND flow_id >= 0),
    flow_node_id TEXT NOT NULL CHECK (length(CAST(flow_node_id AS BLOB)) <= 128),
    reason TEXT NOT NULL CHECK (length(CAST(reason AS BLOB)) <= 48),
    attack_group_id INTEGER CHECK (attack_group_id IS NULL OR (typeof(attack_group_id) = 'integer' AND attack_group_id >= 0)),
    rule_id INTEGER CHECK (rule_id IS NULL OR (typeof(rule_id) = 'integer' AND rule_id BETWEEN 0 AND 4294967295)),
    rule_level TEXT NOT NULL CHECK (length(CAST(rule_level AS BLOB)) <= 16),
    PRIMARY KEY (event_id, logged_at),
    UNIQUE (access_log_id, ordinal, logged_at)
);
CREATE INDEX idx_request_events_retention ON of_request_security_events (logged_at);
CREATE INDEX idx_request_events_node_retention ON of_request_security_events (node_id, logged_at);


-- +goose Down
DROP TABLE of_request_security_events;
ALTER TABLE of_node_access_logs DROP COLUMN detections_truncated;
ALTER TABLE of_node_access_logs DROP COLUMN detection_count;
