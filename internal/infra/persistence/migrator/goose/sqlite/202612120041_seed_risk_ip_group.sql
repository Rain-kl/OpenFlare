-- +goose Up
INSERT INTO of_waf_ip_groups (name, type, builtin_key, enabled, auto_config)
VALUES ('High-risk IP', 'automatic', 'high_risk', TRUE, '{"score_threshold":70}');

-- +goose Down
DELETE FROM of_waf_ip_groups WHERE builtin_key = 'high_risk';
