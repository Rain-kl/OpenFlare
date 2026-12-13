-- +goose Up
ALTER TABLE of_intelligence_progress ADD COLUMN replay_us BIGINT NOT NULL DEFAULT 0;
ALTER TABLE of_intelligence_progress ADD COLUMN replaying BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE of_ip_assessments ADD COLUMN scan_hits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_ip_assessments ADD COLUMN legacy_hits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_ip_assessments ADD COLUMN series_hits INTEGER NOT NULL DEFAULT 0;

ALTER TABLE of_temporal_evidence
    DROP CONSTRAINT of_temporal_evidence_site_route_id_check,
    ADD CONSTRAINT of_temporal_evidence_site_route_id_check CHECK (site_route_id > 0 OR (site_route_id = 0 AND scenario = 'openflare/path-scan'));

-- +goose Down
ALTER TABLE of_temporal_evidence
    DROP CONSTRAINT of_temporal_evidence_site_route_id_check,
    ADD CONSTRAINT of_temporal_evidence_site_route_id_check CHECK (site_route_id > 0);

ALTER TABLE of_ip_assessments DROP COLUMN series_hits;
ALTER TABLE of_ip_assessments DROP COLUMN legacy_hits;
ALTER TABLE of_ip_assessments DROP COLUMN scan_hits;
ALTER TABLE of_intelligence_progress DROP COLUMN replaying;
ALTER TABLE of_intelligence_progress DROP COLUMN replay_us;
