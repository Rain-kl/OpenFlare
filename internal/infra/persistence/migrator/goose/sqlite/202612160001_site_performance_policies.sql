-- +goose Up
CREATE TABLE of_site_performance_policies (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name VARCHAR(100) NOT NULL,
    settings_json TEXT NOT NULL
);
ALTER TABLE of_proxy_routes ADD COLUMN performance_policy_id BIGINT NOT NULL DEFAULT 0;
CREATE INDEX idx_of_proxy_routes_performance_policy_id ON of_proxy_routes (performance_policy_id);

-- +goose StatementBegin
CREATE TRIGGER dirty_edge_site_performance AFTER UPDATE OF settings_json ON of_site_performance_policies
WHEN OLD.settings_json <> NEW.settings_json
BEGIN
    UPDATE of_edge_snapshot_state SET source_revision = source_revision + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER dirty_edge_site_performance;
DROP INDEX idx_of_proxy_routes_performance_policy_id;
ALTER TABLE of_proxy_routes DROP COLUMN performance_policy_id;
DROP TABLE of_site_performance_policies;
