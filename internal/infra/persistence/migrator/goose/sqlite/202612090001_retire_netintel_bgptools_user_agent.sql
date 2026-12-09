-- +goose Up
-- NetIntel 静态数据集已统一通过 Rain-kl/OpenFlare-Data Release 中转拉取，OpenFlare 不再直连 bgp.tools，退役旧配置键。
DELETE FROM w_system_configs WHERE key = 'netintel_bgptools_user_agent';

-- +goose Down
SELECT 1;
