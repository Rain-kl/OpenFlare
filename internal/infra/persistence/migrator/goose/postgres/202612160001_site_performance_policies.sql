-- +goose Up
CREATE TABLE of_site_performance_policies (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    settings_json TEXT NOT NULL
);
ALTER TABLE of_proxy_routes ADD COLUMN performance_policy_id BIGINT NOT NULL DEFAULT 0;
CREATE INDEX idx_of_proxy_routes_performance_policy_id ON of_proxy_routes (performance_policy_id);

CREATE TRIGGER dirty_edge_site_performance AFTER UPDATE OF settings_json ON of_site_performance_policies
FOR EACH ROW WHEN (OLD.settings_json IS DISTINCT FROM NEW.settings_json)
EXECUTE FUNCTION openflare_dirty_edge_snapshot();

-- +goose Down
DROP TRIGGER dirty_edge_site_performance ON of_site_performance_policies;
DROP INDEX idx_of_proxy_routes_performance_policy_id;
ALTER TABLE of_proxy_routes DROP COLUMN performance_policy_id;
DROP TABLE of_site_performance_policies;
