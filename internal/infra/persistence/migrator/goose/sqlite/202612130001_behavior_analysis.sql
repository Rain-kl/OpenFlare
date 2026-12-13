-- +goose Up
ALTER TABLE of_intelligence_progress ADD COLUMN replay_us BIGINT NOT NULL DEFAULT 0;
ALTER TABLE of_intelligence_progress ADD COLUMN replaying BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE of_ip_assessments ADD COLUMN scan_hits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_ip_assessments ADD COLUMN legacy_hits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_ip_assessments ADD COLUMN series_hits INTEGER NOT NULL DEFAULT 0;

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

-- +goose Down
CREATE TABLE of_temporal_evidence_copy (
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
INSERT INTO of_temporal_evidence_copy SELECT * FROM of_temporal_evidence;
DROP TABLE of_temporal_evidence;
ALTER TABLE of_temporal_evidence_copy RENAME TO of_temporal_evidence;
CREATE INDEX idx_temporal_ip_time ON of_temporal_evidence (remote_addr, logged_at, evidence_id);
CREATE INDEX idx_temporal_node_time ON of_temporal_evidence (node_id, logged_at);

ALTER TABLE of_ip_assessments DROP COLUMN series_hits;
ALTER TABLE of_ip_assessments DROP COLUMN legacy_hits;
ALTER TABLE of_ip_assessments DROP COLUMN scan_hits;
ALTER TABLE of_intelligence_progress DROP COLUMN replaying;
ALTER TABLE of_intelligence_progress DROP COLUMN replay_us;
