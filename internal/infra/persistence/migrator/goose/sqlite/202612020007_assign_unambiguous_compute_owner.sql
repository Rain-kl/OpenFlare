-- +goose Up
WITH single_owner AS (
    SELECT MIN(id) AS id
    FROM w_users
    WHERE is_active = true AND is_admin = true AND username <> 'system'
    HAVING COUNT(*) = 1
)
UPDATE of_compute_projects
SET owner_user_id = (SELECT id FROM single_owner)
WHERE owner_user_id = 0 AND EXISTS (SELECT 1 FROM single_owner);

-- +goose Down
SELECT 1;
