-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE IF NOT EXISTS of_node_access_logs__before_202612110100 CLONE AS of_node_access_logs;
CREATE TABLE IF NOT EXISTS w_user_access_logs__before_202612110100 CLONE AS w_user_access_logs;

SELECT throwIf(
    (SELECT count() FROM of_node_access_logs__before_202612110100) != (SELECT count() FROM of_node_access_logs)
    OR (SELECT count() FROM w_user_access_logs__before_202612110100) != (SELECT count() FROM w_user_access_logs),
    'ClickHouse access log backup is incomplete'
);

-- +goose Down
-- Preserve the pre-rebuild copies.
SELECT 1;
