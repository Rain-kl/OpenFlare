-- +goose Up
DROP TABLE IF EXISTS of_ip_assessments;
CREATE TABLE of_ip_assessments (
    remote_addr TEXT NOT NULL,
    assessed_us BIGINT NOT NULL,
    score INTEGER NOT NULL DEFAULT 0 CHECK (score BETWEEN 0 AND 100),
    observed INTEGER NOT NULL DEFAULT 0,
    eligible INTEGER NOT NULL DEFAULT 0,
    episodes INTEGER NOT NULL DEFAULT 0,
    last_hit_us BIGINT NOT NULL DEFAULT 0,
    window_truncated BOOLEAN NOT NULL DEFAULT FALSE,
    mixed_traffic BOOLEAN NOT NULL DEFAULT FALSE,
    signals_json TEXT NOT NULL DEFAULT '[]',
    model_version TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (remote_addr, assessed_us)
);
CREATE INDEX idx_ip_assessments_time ON of_ip_assessments (assessed_us);
CREATE INDEX idx_ip_assessments_hits ON of_ip_assessments (last_hit_us DESC) WHERE score > 0;
CREATE INDEX idx_ip_assessments_score ON of_ip_assessments (score, assessed_us DESC);

ALTER TABLE of_temporal_evidence
    DROP CONSTRAINT of_temporal_evidence_site_route_id_check,
    ADD CONSTRAINT of_temporal_evidence_site_route_id_check CHECK (site_route_id >= 0);

-- +goose Down
ALTER TABLE of_temporal_evidence
    DROP CONSTRAINT of_temporal_evidence_site_route_id_check,
    ADD CONSTRAINT of_temporal_evidence_site_route_id_check CHECK (site_route_id > 0 OR (site_route_id = 0 AND scenario = 'openflare/path-scan'));

DROP TABLE IF EXISTS of_ip_assessments;
CREATE TABLE of_ip_assessments (
    remote_addr TEXT NOT NULL,
    assessed_us BIGINT NOT NULL,
    observed INTEGER NOT NULL,
    eligible INTEGER NOT NULL,
    episodes INTEGER NOT NULL,
    last_hit_us BIGINT NOT NULL,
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
