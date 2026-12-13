-- +goose Up
-- Controller checkpoints and versioned review results stay on the primary.
CREATE TABLE of_intelligence_progress (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    revision BIGINT NOT NULL DEFAULT 0,
    backend TEXT NOT NULL DEFAULT '',
    after_id BIGINT NOT NULL DEFAULT 0,
    through_id BIGINT NOT NULL DEFAULT 0,
    last_ip TEXT NOT NULL DEFAULT '',
    started_us BIGINT NOT NULL DEFAULT 0,
    refreshed_us BIGINT NOT NULL DEFAULT 0,
    processed BIGINT NOT NULL DEFAULT 0,
    total BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE of_ip_assessments (
    remote_addr TEXT NOT NULL,
    assessed_us BIGINT NOT NULL,
    observed INTEGER NOT NULL,
    eligible INTEGER NOT NULL,
    episodes INTEGER NOT NULL,
    last_hit_us BIGINT NOT NULL,
    model_version TEXT NOT NULL,
    PRIMARY KEY (remote_addr, assessed_us)
);
CREATE INDEX idx_ip_assessments_time ON of_ip_assessments (assessed_us);
CREATE INDEX idx_ip_assessments_hits ON of_ip_assessments (last_hit_us DESC) WHERE episodes > 0;

-- +goose Down
DROP TABLE of_ip_assessments;
DROP TABLE of_intelligence_progress;
