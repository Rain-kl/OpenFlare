-- +goose Up
DROP TABLE IF EXISTS of_ip_assessments;
CREATE TABLE of_ip_assessments (
    remote_addr TEXT NOT NULL,
    assessed_us INTEGER NOT NULL,
    score INTEGER NOT NULL DEFAULT 0 CHECK (score BETWEEN 0 AND 100),
    observed INTEGER NOT NULL DEFAULT 0,
    eligible INTEGER NOT NULL DEFAULT 0,
    episodes INTEGER NOT NULL DEFAULT 0,
    last_hit_us INTEGER NOT NULL DEFAULT 0,
    window_truncated BOOLEAN NOT NULL DEFAULT FALSE,
    mixed_traffic BOOLEAN NOT NULL DEFAULT FALSE,
    signals_json TEXT NOT NULL DEFAULT '[]',
    model_version TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (remote_addr, assessed_us)
);
CREATE INDEX idx_ip_assessments_time ON of_ip_assessments (assessed_us);
CREATE INDEX idx_ip_assessments_hits ON of_ip_assessments (last_hit_us DESC) WHERE score > 0;
CREATE INDEX idx_ip_assessments_score ON of_ip_assessments (score, assessed_us DESC);

CREATE TABLE of_temporal_evidence_copy (
    evidence_id TEXT NOT NULL CHECK (length(evidence_id) = 64),
    logged_at DATETIME NOT NULL,
    started_at_unix_us INTEGER NOT NULL CHECK (started_at_unix_us > 0),
    available_at_unix_us INTEGER NOT NULL CHECK (available_at_unix_us >= started_at_unix_us),
    site_route_id INTEGER NOT NULL CHECK (site_route_id >= 0),
    host TEXT NOT NULL CHECK (length(host) BETWEEN 1 AND 253),
    remote_addr TEXT NOT NULL CHECK (length(remote_addr) BETWEEN 1 AND 45),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    scenario TEXT NOT NULL CHECK (length(scenario) BETWEEN 1 AND 128),
    scenario_version TEXT NOT NULL CHECK (length(scenario_version) BETWEEN 1 AND 64),
    event_count INTEGER NOT NULL CHECK (event_count > 1),
    request_ids TEXT NOT NULL CHECK (length(request_ids) BETWEEN 65 AND 527),
    PRIMARY KEY (logged_at, evidence_id)
);
INSERT INTO of_temporal_evidence_copy SELECT * FROM of_temporal_evidence;
DROP TABLE of_temporal_evidence;
ALTER TABLE of_temporal_evidence_copy RENAME TO of_temporal_evidence;
CREATE INDEX idx_temporal_ip_time ON of_temporal_evidence (remote_addr, logged_at, evidence_id);
CREATE INDEX idx_temporal_node_time ON of_temporal_evidence (node_id, logged_at);

-- +goose Down
CREATE TABLE of_temporal_evidence_copy (
    evidence_id TEXT NOT NULL CHECK (length(evidence_id) = 64),
    logged_at DATETIME NOT NULL,
    started_at_unix_us INTEGER NOT NULL CHECK (started_at_unix_us > 0),
    available_at_unix_us INTEGER NOT NULL CHECK (available_at_unix_us >= started_at_unix_us),
    site_route_id INTEGER NOT NULL CHECK (site_route_id > 0 OR (site_route_id = 0 AND scenario = 'openflare/path-scan')),
    host TEXT NOT NULL CHECK (length(host) BETWEEN 1 AND 253),
    remote_addr TEXT NOT NULL CHECK (length(remote_addr) BETWEEN 1 AND 45),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    scenario TEXT NOT NULL CHECK (length(scenario) BETWEEN 1 AND 128),
    scenario_version TEXT NOT NULL CHECK (length(scenario_version) BETWEEN 1 AND 64),
    event_count INTEGER NOT NULL CHECK (event_count > 1),
    request_ids TEXT NOT NULL CHECK (length(request_ids) BETWEEN 65 AND 527),
    PRIMARY KEY (logged_at, evidence_id)
);
INSERT INTO of_temporal_evidence_copy SELECT * FROM of_temporal_evidence;
DROP TABLE of_temporal_evidence;
ALTER TABLE of_temporal_evidence_copy RENAME TO of_temporal_evidence;
CREATE INDEX idx_temporal_ip_time ON of_temporal_evidence (remote_addr, logged_at, evidence_id);
CREATE INDEX idx_temporal_node_time ON of_temporal_evidence (node_id, logged_at);

DROP TABLE IF EXISTS of_ip_assessments;
CREATE TABLE of_ip_assessments (
    remote_addr TEXT NOT NULL,
    assessed_us INTEGER NOT NULL,
    observed INTEGER NOT NULL,
    eligible INTEGER NOT NULL,
    episodes INTEGER NOT NULL,
    last_hit_us INTEGER NOT NULL,
    model_version TEXT NOT NULL,
    scan_hits INTEGER NOT NULL DEFAULT 0,
    legacy_hits INTEGER NOT NULL DEFAULT 0,
    series_hits INTEGER NOT NULL DEFAULT 0,
    scan_score INTEGER NOT NULL DEFAULT 0,
    http_checked INTEGER,
    http_unknown INTEGER NOT NULL DEFAULT 0,
    http_hits INTEGER NOT NULL DEFAULT 0,
    unattributed_hits INTEGER,
    window_truncated BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (remote_addr, assessed_us)
);
CREATE INDEX idx_ip_assessments_time ON of_ip_assessments (assessed_us);
CREATE INDEX idx_ip_assessments_hits ON of_ip_assessments (last_hit_us DESC) WHERE episodes > 0;
