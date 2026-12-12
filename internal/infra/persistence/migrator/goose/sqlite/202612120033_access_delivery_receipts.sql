-- +goose Up
-- Controller coordination only. This ledger stays on the primary database
-- when request facts move between relational storage and ClickHouse.
CREATE TABLE w_access_delivery_receipts (
    node_id TEXT NOT NULL CHECK (length(CAST(node_id AS BLOB)) BETWEEN 1 AND 64),
    batch_id TEXT NOT NULL CHECK (length(batch_id) = 32 AND length(CAST(batch_id AS BLOB)) = 32 AND batch_id NOT GLOB '*[^0-9a-f]*' AND batch_id <> '00000000000000000000000000000000'),
    digest TEXT NOT NULL CHECK (length(digest) = 64 AND length(CAST(digest AS BLOB)) = 64 AND digest NOT GLOB '*[^0-9a-f]*'),
    issued_at INTEGER NOT NULL CHECK (issued_at > 0),
    item_count INTEGER NOT NULL CHECK (item_count BETWEEN 1 AND 256),
    pending_ids TEXT CHECK (pending_ids IS NULL OR length(CAST(pending_ids AS BLOB)) BETWEEN 3 AND 8192),
    PRIMARY KEY (node_id, batch_id)
) STRICT;
CREATE INDEX idx_delivery_retention ON w_access_delivery_receipts (issued_at) WHERE pending_ids IS NULL;
CREATE INDEX idx_delivery_unresolved ON w_access_delivery_receipts (issued_at) WHERE pending_ids IS NOT NULL;

-- +goose Down
DROP TABLE w_access_delivery_receipts;
