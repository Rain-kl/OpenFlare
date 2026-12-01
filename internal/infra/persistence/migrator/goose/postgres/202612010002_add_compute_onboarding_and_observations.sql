-- +goose Up
ALTER TABLE of_nodes ADD COLUMN host_fingerprint VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN compute_invoke_socket VARCHAR(512) NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN compute_direct_listen VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE of_nodes ADD COLUMN compute_advertised_direct_url VARCHAR(512) NOT NULL DEFAULT '';

CREATE TABLE of_compute_relay_attachments (
    id BIGSERIAL PRIMARY KEY,
    compute_node_id BIGINT NOT NULL,
    relay_id BIGINT NOT NULL,
    service_name VARCHAR(128) NOT NULL,
    transport VARCHAR(16) NOT NULL DEFAULT 'noise',
    session_token VARCHAR(128) NOT NULL DEFAULT '',
    rtt_ms BIGINT NOT NULL DEFAULT 0,
    active_streams BIGINT NOT NULL DEFAULT 0,
    compute_verified BOOLEAN NOT NULL DEFAULT FALSE,
    relay_verified BOOLEAN NOT NULL DEFAULT FALSE,
    last_error TEXT NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMPTZ NOT NULL,
    observed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
CREATE UNIQUE INDEX idx_of_compute_relay_node_relay ON of_compute_relay_attachments (compute_node_id, relay_id);
CREATE INDEX idx_of_compute_relay_relay ON of_compute_relay_attachments (relay_id, lease_expires_at);
CREATE UNIQUE INDEX idx_of_compute_relay_service ON of_compute_relay_attachments (relay_id, service_name);

CREATE TABLE of_compute_path_observations (
    id BIGSERIAL PRIMARY KEY,
    edge_node_id BIGINT NOT NULL,
    compute_node_id BIGINT NOT NULL,
    path_kind VARCHAR(16) NOT NULL,
    relay_id BIGINT NOT NULL DEFAULT 0,
    source VARCHAR(16) NOT NULL DEFAULT 'probe',
    outcome VARCHAR(32) NOT NULL,
    diagnostic_code VARCHAR(32) NOT NULL,
    rtt_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
    http_code INTEGER NOT NULL DEFAULT 0,
    detail TEXT NOT NULL DEFAULT '',
    observed_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
CREATE UNIQUE INDEX idx_of_compute_obs_key ON of_compute_path_observations (edge_node_id, compute_node_id, path_kind, relay_id);
CREATE INDEX idx_of_compute_obs_compute ON of_compute_path_observations (compute_node_id, observed_at);
CREATE INDEX idx_of_compute_obs_edge ON of_compute_path_observations (edge_node_id, observed_at);

-- +goose Down
DROP TABLE of_compute_path_observations;
DROP TABLE of_compute_relay_attachments;
ALTER TABLE of_nodes DROP COLUMN compute_advertised_direct_url;
ALTER TABLE of_nodes DROP COLUMN compute_direct_listen;
ALTER TABLE of_nodes DROP COLUMN compute_invoke_socket;
ALTER TABLE of_nodes DROP COLUMN host_fingerprint;
