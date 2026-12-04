-- +goose Up
DROP INDEX IF EXISTS idx_of_compute_deployments_upload;
CREATE UNIQUE INDEX idx_of_compute_deployments_upload ON of_compute_deployments (upload_id) WHERE upload_id > 0;

-- +goose Down
DROP INDEX IF EXISTS idx_of_compute_deployments_upload;
CREATE UNIQUE INDEX idx_of_compute_deployments_upload ON of_compute_deployments (upload_id);
