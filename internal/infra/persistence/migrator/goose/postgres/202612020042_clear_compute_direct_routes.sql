-- +goose Up
UPDATE of_nodes SET compute_connection_mode = '' WHERE compute_connection_mode = 'direct';
DELETE FROM of_compute_path_observations WHERE path_kind = 'direct';

-- +goose Down
SELECT 1;
