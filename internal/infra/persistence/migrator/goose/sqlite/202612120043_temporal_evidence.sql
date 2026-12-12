-- +goose Up
CREATE TABLE of_temporal_evidence (
    evidence_id TEXT NOT NULL CHECK (length(evidence_id) = 64),
    logged_at DATETIME NOT NULL,
    started_at_unix_us INTEGER NOT NULL CHECK (started_at_unix_us > 0),
    available_at_unix_us INTEGER NOT NULL CHECK (available_at_unix_us >= started_at_unix_us),
    site_route_id INTEGER NOT NULL CHECK (site_route_id > 0),
    host TEXT NOT NULL CHECK (length(host) BETWEEN 1 AND 253),
    remote_addr TEXT NOT NULL CHECK (length(remote_addr) BETWEEN 1 AND 45),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    scenario TEXT NOT NULL CHECK (length(scenario) BETWEEN 1 AND 128),
    scenario_version TEXT NOT NULL CHECK (length(scenario_version) BETWEEN 1 AND 64),
    event_count INTEGER NOT NULL CHECK (event_count > 1),
    request_ids TEXT NOT NULL CHECK (length(request_ids) BETWEEN 65 AND 527),
    PRIMARY KEY (logged_at, evidence_id)
);
CREATE INDEX idx_temporal_ip_time ON of_temporal_evidence (remote_addr, logged_at, evidence_id);
CREATE INDEX idx_temporal_node_time ON of_temporal_evidence (node_id, logged_at);

-- +goose Down
DROP TABLE of_temporal_evidence;
