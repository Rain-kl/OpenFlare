-- +goose Up
ALTER TABLE of_nodes ADD COLUMN owner_user_id BIGINT NOT NULL DEFAULT 0;
CREATE INDEX idx_of_nodes_owner_user_id ON of_nodes (owner_user_id);
ALTER TABLE of_node_tags ADD COLUMN owner_user_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE of_node_tags ADD COLUMN kind VARCHAR(16) NOT NULL DEFAULT 'ordinary'
    CHECK (kind IN ('ordinary', 'region'));
CREATE UNIQUE INDEX uidx_of_node_tags_owner_slug ON of_node_tags (owner_user_id, slug);
DROP INDEX uidx_of_node_tags_slug;

-- +goose Down
CREATE UNIQUE INDEX uidx_of_node_tags_slug ON of_node_tags (slug);
DROP INDEX uidx_of_node_tags_owner_slug;
ALTER TABLE of_node_tags DROP COLUMN kind;
ALTER TABLE of_node_tags DROP COLUMN owner_user_id;
DROP INDEX idx_of_nodes_owner_user_id;
ALTER TABLE of_nodes DROP COLUMN owner_user_id;
