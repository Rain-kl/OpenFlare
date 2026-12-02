-- +goose Up
DELETE FROM of_compute_relay_attachments WHERE relay_id < 2147483648;
UPDATE of_compute_relay_attachments SET relay_id = relay_id - 2147483648;
DELETE FROM of_compute_path_observations WHERE path_kind = 'relay';

-- +goose Down
UPDATE of_compute_relay_attachments SET relay_id = relay_id + 2147483648;
