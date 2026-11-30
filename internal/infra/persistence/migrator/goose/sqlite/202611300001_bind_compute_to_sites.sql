-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN compute_project_id BIGINT;
CREATE INDEX idx_of_proxy_routes_compute_project_id ON of_proxy_routes (compute_project_id);

-- +goose Down
DROP INDEX idx_of_proxy_routes_compute_project_id;
ALTER TABLE of_proxy_routes DROP COLUMN compute_project_id;
