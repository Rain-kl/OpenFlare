-- +goose Up
ALTER TABLE of_temporal_evidence
    DROP CONSTRAINT IF EXISTS temporal_identity,
    ADD CONSTRAINT temporal_identity CHECK length(evidence_id) = 64
        AND started_at_unix_us > 0 AND available_at_unix_us >= started_at_unix_us
        AND (site_route_id BETWEEN 1 AND 9223372036854775807 OR (site_route_id = 0 AND scenario = 'openflare/path-scan'));

-- +goose Down
ALTER TABLE of_temporal_evidence
    DROP CONSTRAINT IF EXISTS temporal_identity,
    ADD CONSTRAINT temporal_identity CHECK length(evidence_id) = 64
        AND started_at_unix_us > 0 AND available_at_unix_us >= started_at_unix_us
        AND (site_route_id BETWEEN 1 AND 9223372036854775807);
