-- +goose Up
ALTER TABLE of_nodes ADD COLUMN ofc_peer_links_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE of_nodes DROP COLUMN ofc_peer_links_at;
