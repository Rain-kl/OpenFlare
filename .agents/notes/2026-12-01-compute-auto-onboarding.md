# Compute 自动接入与 Tunnel 边界剥离

- 将 Compute 公网接入与常规内网穿透 Tunnel（`of_tunnels` / `openflared`）彻底剥离：移除 `of_tunnels.compute_node_id`、`of_tunnels.compute_call_seed`、`internal/apps/openflare/tunnel/compute.go` 与 `openflare-compute` 的 `--tunnel-id` / `--tunnel-call-key` 参数。
- `openflare-compute` 启动后按 **本机 Unix Socket（priority 1）→ 直连 HTTP(S)（priority 2）→ 中继内网穿透（priority 3）** 主动自检并上报 `host_fingerprint`、`invoke_socket_path` / `invoke_socket_ready`、`direct_url` / `direct_self_probe_ok` 及已建连的 `connected_relays`。
- 控制面依据在线 Edge 与观测结果通过 `compute_onboarding.v1` 下发 `relay_required` 与候选 Relay；仅当在线 Edge 无法被同机 Unix Socket 或直连 HTTP(S) 覆盖时，Compute 才探测 Relay 并经 `/api/v1/agent/compute/relays/negotiate` 建立直接到 Relay 的 Rathole Noise 会话（`of_compute_relay_attachments`）。覆盖恢复后自动回收进入待机。
- `of_compute_path_observations` 汇总 Edge 主动诊断、后台周期探测与真实调用的观测；拓扑快照过滤已失效配置下的陈旧观测，仅展示实测链路与四类明确诊断码（`no_candidate_paths`、`connection_failed`、`auth_failed`、`executor_not_ready`）。
- 直连端点支持 HTTP 与 HTTPS，前端仅在配置明文 HTTP 时提示风险，不强制拦截。
