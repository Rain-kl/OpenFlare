# Agent Note: 收敛 SmartDNS 至 Rust 唯一实现并退役内嵌与 Go 引擎

Status: implemented

<!--
  相关参考：
  - 原双端设计与性能基准：[2026-11-27-smartdns-policy-plane.md](../feature/2026-11-27-smartdns-policy-plane.md)
  - 双栈与 CNAME 分流：[2026-12-25-smartdns-cname-routing.md](../feature/2026-12-25-smartdns-cname-routing.md)
-->

## Problem

SmartDNS 此前同时维护两套权威解析与选点实现：控制面 Go 侧（`embedded_go_dns.go`、`scoring.go`、`jdm_eval.go`、`jdm_condition.go` 中的 `evalCondition`）与独立 Rust 进程 `openflare-dns`（`components/dns/`）。后续每增加一种 DNS 记录类型或分支路由字段（如 `CNAME` 分流），都要在两种语言间重复实现与对齐。

同时，主控 `openflare-server` 在 CI 与镜像构建中统一采用 `CGO_ENABLED=0` 与 `-tags sqlite_modernc`，通过 CGO / `purego` / WASM 将 `openflare-dns`（含 `zen-engine` / `rquickjs` 与多路 `SO_REUSEPORT` UDP/TCP 运行时）嵌入 Go 进程会破坏跨平台零 CGO 构建与故障隔离。

## Decision

1. **Rust `openflare-dns` 是唯一的权威 DNS 与选点求值实现**：
   - 删除 `internal/apps/openflare/smartdns/{embedded_go_dns.go,embedded_go_dns_test.go,embedded_runner.go}` 与 `internal/controlplane/dns/smartdns/{scoring.go,scoring_test.go,jdm_eval.go}`，并移除 `jdm.go` / `jdm_condition.go` 中仅服务于 Go 求值的 `EvalContext`、`PolicyDecision`、`evalCondition` 与 `condParser`，以及 `policies.go` 中无剩余调用的 `MatchPolicyForDomain` / `MatchDomainPattern`。
   - Go 控制面仅保留策略 CRUD、可视化流程到 JDM JSON 的编译与结构校验（`jdm.go`、`jdm_condition.go` 词法器、`jdm_predicates.go`、`jdm_validate.go`）、快照发布与实例管理。

2. **决策模拟器经现有控制 WebSocket 委派给在线 `openflare-dns` 实例**：
   - `run_serve` 在创建主控客户端前为 Rustls 指定默认的 `ring`。HTTP 客户端与规则引擎的依赖同时启用了 `ring` 和 `aws-lc-rs`。依赖 Rustls 自动选择时，WSS 任务会在发送 ClientHello 前退出，HTTPS 心跳和快照轮询却仍可正常工作。用 `cargo test --locked --manifest-path components/dns/Cargo.toml --test control_wss` 在新进程中验证，避免其他测试预先设置默认后端掩盖故障。
   - 在 `internal/openflare/protocol/smartdns.go` 与 `components/dns/src/protocol.rs` 新增 `dns_simulate_request` / `dns_simulate_response` 帧及共享响应结构；`control.rs` 的 WS 循环拆分读写后调用 `engine::simulate_resolution`（与线上 DNS 共用 `evaluate_and_select_inner`，热路径 `collect_trace = false` 不分配 trace 数组；模拟路径开启 `zen_engine::EvaluationOptions { trace: true }` 采集 `matched_nodes` 与 `matched_conditions`）。
   - `internal/apps/openflare/websocket/dns_hub.go` 提供 `SimulateDNS`，选择在线连接并等待响应（5 秒超时、断连即时唤醒并清理 `pendingSims`）；无在线实例、断连或超时返回 HTTP `503`。
   - 当请求显式指定 `policy_id` 时，控制面携带 `cpdns.GetStoredSnapshotPolicy` 读取的策略载荷供 Rust 编译试算（支持尚未发布或已禁用的策略）。

3. **退役控制面内嵌/托管启动配置，保留旧表结构兼容**：
   - 移除 `internal/infra/config/`、`config.example.yaml`、`.env.example` 中的 `smartdns.{enabled,listen_addr,binary_path,embedded_name,data_dir}` 配置项与环境变量，移除 `bootstrap/runtime.go` 的 `smartdns.StartEmbeddedRunner` 调用及 `instance_session.go` 中的 `EnsureEmbeddedInstance` / `RecordEmbedded*` 入口，移除 `model.DNSInstanceModeEmbedded` 常量。
   - 数据库 `of_dns_instances` 表与 `mode` 列保持不变（无破坏性迁移）；解除 `DeleteInstance` 对 `mode = "embedded"` 存量记录的删除锁定，便于运维清理旧记录。

## Alternatives considered

- **用 CGO / `purego` 将 Rust `openflare-dns` 编译为静态库/动态库嵌入 `openflare-server`**：会破坏项目 `CGO_ENABLED=0` 的交叉编译与纯 Go 构建体系（`linux/darwin/windows` × `amd64/arm64`），并把 Tokio 与 `rquickjs` 的 C 崩溃风险带入主控进程。
- **编译为 WASM 经 `wazero` 执行**：`openflare-dns` 依赖多线程 Tokio、`SO_REUSEPORT` UDP/TCP 与 `rquickjs` C 代码，无法直接作为 WASI 权威 DNS 服务器运行；若只把评分编译为 WASM，仍需 Go 实现 DNS 协议层，无法消除双端维护。
- **在 `openflare-server` 镜像/发行包中随附 `openflare-dns` 并用子进程托管**：虽保持零 CGO，但增加主控打包矩阵负担（当前 `openflare-dns` 仅发布 Linux 目标），且控制台与独立 DNS 节点本身已解耦，因此直接收敛为纯独立 Rust 部署。
- **继续保留 Go 侧 `scoring.go` / `jdm_eval.go` 仅服务于决策模拟器**：仍需长期维护两套评分与 JDM 求值实现，且无法反映真实 `openflare-dns`（含本机 GeoIP 库与 `zen-engine`）的行为。
- **直接删除决策模拟器功能**：会破坏已发布的 `/api/v1/d/smartdns/simulate`、Automation API / CLI 与控制台抽屉体验；改为 WS 委派可在零 Go 选点代码前提下保留完整能力。

## Consequences

- 收益：DNS 协议应答、JDM 求值与四阶段选点彻底收敛为 Rust 单一实现，后续扩展 `CNAME` 等能力只需修改 `components/dns/` 与 Go 侧 JDM 编译校验；模拟器返回与线上权威实例一致的结果（含真实 GeoIP 与 `zen-engine` 执行轨迹）；移除主控启动配置与内嵌运行面，净删千余行 Go 代码。
- 代价：部署 SmartDNS 必须至少运行一台独立 `openflare-dns` 实例，决策模拟器在无在线实例（或实例版本早于本变更）时返回 HTTP `503`；单台主控直接从本地连接的 `dnsInstanceHub` 选择实例（多副本跨节点 WS 模拟中继留待有需求时按 `runtime_log_relay.go` 模式补充）。
- 验证边界：需同步升级控制面与独立 `openflare-dns` 实例后方可使用远程决策模拟；存量 `mode = "embedded"` 数据库记录不再受保护，管理员可在控制台手动删除。
