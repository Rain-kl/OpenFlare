-- +goose Up
ALTER TABLE of_proxy_routes ADD COLUMN site_oidc_source_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE of_proxy_routes ADD COLUMN site_oidc_issuer TEXT NOT NULL DEFAULT '';
ALTER TABLE of_proxy_routes ADD COLUMN site_oidc_subjects TEXT NOT NULL DEFAULT '';
ALTER TABLE of_proxy_routes ADD COLUMN site_oidc_emails TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_of_proxy_routes_site_oidc_source_id ON of_proxy_routes (site_oidc_source_id) WHERE site_oidc_source_id > 0;

-- +goose Down
DROP INDEX idx_of_proxy_routes_site_oidc_source_id;
ALTER TABLE of_proxy_routes DROP COLUMN site_oidc_emails;
ALTER TABLE of_proxy_routes DROP COLUMN site_oidc_subjects;
ALTER TABLE of_proxy_routes DROP COLUMN site_oidc_issuer;
ALTER TABLE of_proxy_routes DROP COLUMN site_oidc_source_id;
